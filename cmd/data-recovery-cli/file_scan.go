package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/recovery"
	"data-recovery/internal/scanevent"
	"data-recovery/internal/session"
	"data-recovery/internal/surface"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/types"
)

func scanOrRecover(ctx context.Context, opt fileOptions, out map[string]any) error {
	engine := recovery.NewEngine()
	defer engine.Shutdown()
	if opt.command == "recover" {
		info, err := targetrecovery.ReadReportDetails(ctx, opt.input)
		if err != nil {
			return err
		}
		report := info.Snapshot
		out["reportSHA256"] = info.SHA256
		out["drivePath"], out["filesFound"] = report.DrivePath, len(report.Files)
		return recoverSelected(ctx, engine, opt, report, out)
	}

	meta := session.Snapshot{DrivePath: opt.input, Mode: string(opt.scan.Mode), IncludeDeletedPartitions: opt.scan.IncludeDeletedPartitions}
	if opt.command == "scan-resume" {
		if _, err := os.Stat(filepath.Join(opt.input, "session.json")); err != nil {
			return err
		}
		store, err := session.NewStoreInDir(opt.input)
		if err != nil {
			return err
		}
		saved, err := store.Load()
		if err != nil {
			return err
		}
		if saved == nil || saved.Completed || saved.DrivePath == "" {
			return errors.New("缺少可续扫的未完成会话")
		}
		meta = *saved
		opt.scan = types.ScanOptions{Mode: types.ScanMode(meta.Mode), IncludeDeletedPartitions: meta.IncludeDeletedPartitions}
		out["resumeOffset"] = meta.CarverResumeOffset
	}
	out["drivePath"], out["mode"], out["output"] = meta.DrivePath, meta.Mode, opt.output
	if opt.command == "scan-and-recover" {
		if !opt.recover.AllowSameDisk {
			if err := disk.ValidateOutputPath(meta.DrivePath, opt.output); err != nil {
				return err
			}
		}
	} else {
		if err := disk.ValidateOutputPath(meta.DrivePath, filepath.Dir(opt.output)); err != nil {
			return err
		}
		if _, err := os.Lstat(opt.output); !os.IsNotExist(err) {
			return fmt.Errorf("报告文件已存在或无法访问: %s", opt.output)
		}
		if info, err := os.Stat(filepath.Dir(opt.output)); err != nil || !info.IsDir() {
			return fmt.Errorf("报告目录不存在或无法访问: %s", filepath.Dir(opt.output))
		}
	}

	result, err := runFileScan(ctx, engine, opt, &meta, out)
	if err != nil {
		return err
	}
	out["filesFound"], out["skippedBytes"], out["zeroFilledBytes"] = len(result.Files), result.SkippedBytes, result.ZeroFilledBytes
	if opt.command == "scan-and-recover" {
		meta.Files = result.Files
		if err := recoverSelected(ctx, engine, opt, &meta, out); err != nil {
			return err
		}
	}
	if result.SkippedBytes > 0 || result.ZeroFilledBytes > 0 {
		return errPartial
	}
	return nil
}

func runFileScan(ctx context.Context, engine *recovery.Engine, opt fileOptions, meta *session.Snapshot, out map[string]any) (*types.ScanResult, error) {
	var cp *fileCheckpoint
	var stop func() bool
	var progressMu sync.Mutex
	lastPct := -1
	cb := recovery.ScanCallbacks{
		OnRegistered: func() {
			stop = context.AfterFunc(ctx, func() { engine.Stop() })
		},
		OnSourceFingerprint: func(fp string, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			meta.SourceFingerprint = fp
			if opt.checkpoint != "" {
				cp, err = newFileCheckpoint(opt.checkpoint, meta, engine)
				if err != nil {
					return err
				}
				out["checkpoint"] = opt.checkpoint
			}
			return nil
		},
		OnFileFound: func(f *types.RecoveredFile) {
			if cp != nil {
				cp.stream.Add(f)
			}
		},
		OnProgress: func(p types.ScanProgress) {
			progressMu.Lock()
			defer progressMu.Unlock()
			if int(p.Percent) > lastPct {
				lastPct = int(p.Percent)
				fmt.Fprintf(os.Stderr, "\r[scan] %3d%% %s files=%d", lastPct, p.Phase, p.FilesFound)
			}
			if cp != nil {
				cp.update(p)
			}
		},
	}
	if opt.command == "scan-resume" {
		var err error
		cb, err = recovery.PrepareResume(meta, cb)
		if err != nil {
			return nil, err
		}
	}
	result, err := engine.ScanWithOptions(meta.DrivePath, opt.scan, cb)
	if stop != nil {
		stop()
	}
	fmt.Fprintln(os.Stderr)
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	diagnostics := scanDiagnostics(engine)
	out["diagnostics"] = diagnostics
	if err == nil && opt.command != "scan-and-recover" {
		report := targetrecovery.Report{ScanResult: result, DrivePath: meta.DrivePath, SourceFingerprint: meta.SourceFingerprint, Mode: meta.Mode, Forensic: meta.IncludeDeletedPartitions, Completed: true, Diagnostics: diagnostics}
		err = targetrecovery.WriteReport(opt.output, report)
	}
	if cp != nil {
		var completed *types.ScanResult
		if err == nil {
			completed = result
		}
		err = errors.Join(err, cp.finish(completed))
		out["carverResumeOffset"] = cp.meta.CarverResumeOffset
	}
	return result, err
}

// Checkpoints are append-only during scanning. Resuming reads the previous
// generation without modifying it. A new --checkpoint gets its own directory.
type fileCheckpoint struct {
	meta   session.Snapshot
	engine *recovery.Engine
	store  *session.Store
	watch  *surface.Directory
	stream *scanevent.Stream
	last   time.Time
	err    error
}

func newFileCheckpoint(dir string, meta *session.Snapshot, engine *recovery.Engine) (*fileCheckpoint, error) {
	if err := disk.ValidateOutputPath(meta.DrivePath, dir); err != nil {
		return nil, err
	}
	for _, part := range strings.Split(filepath.ToSlash(dir), "/") {
		if part == ".." {
			return nil, errors.New("断点目录请使用完整路径，不能包含父目录跳转")
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(dir)
	if name == "." || !filepath.IsLocal(name) {
		return nil, errors.New("无效的断点目录名")
	}
	root, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir(name, 0700); err != nil {
		return nil, err
	}
	info, err := root.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil, errors.New("无法核实断点目录")
	}
	checkRoot, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return nil, err
	}
	defer checkRoot.Close()
	current, err := checkRoot.Lstat(name)
	if err != nil || !os.SameFile(info, current) {
		return nil, errors.New("断点目录已替换")
	}
	watch, err := surface.WatchDirectory(dir)
	if err != nil {
		return nil, err
	}
	store, err := session.NewStoreInDir(dir)
	if err != nil {
		_ = watch.Close()
		return nil, err
	}
	cp := &fileCheckpoint{meta: *meta, engine: engine, store: store, watch: watch, last: time.Now()}
	cp.meta.SavedAt = time.Time{}
	if err := store.Save(cp.meta); err != nil {
		_ = watch.Close()
		return nil, err
	}
	cp.meta.Files = nil
	prior := make(map[string]struct{}, len(meta.Files))
	for _, f := range meta.Files {
		if f != nil {
			prior[f.ID] = struct{}{}
		}
	}
	cp.stream = scanevent.NewStream(func(files []*types.RecoveredFile) error {
		fresh := files[:0]
		for _, f := range files {
			if _, ok := prior[f.ID]; !ok {
				fresh = append(fresh, f)
			}
		}
		if err := watch.Check(); err != nil {
			return err
		}
		return store.AppendFiles(fresh)
	})
	return cp, nil
}

func (cp *fileCheckpoint) update(p types.ScanProgress) {
	cp.meta.Progress = scanevent.MergeProgress(cp.meta.Progress, p)
	if cp.err != nil || time.Since(cp.last) < 5*time.Second {
		return
	}
	cp.last = time.Now()
	cp.err = cp.save(nil)
	if cp.err != nil {
		go cp.engine.Stop()
	}
}

func (cp *fileCheckpoint) finish(result *types.ScanResult) error {
	defer cp.watch.Close()
	if err := cp.stream.Close(); err != nil {
		return err
	}
	if cp.err != nil {
		return cp.err
	}
	return cp.save(result)
}

func (cp *fileCheckpoint) save(result *types.ScanResult) error {
	// Sample the durable carving boundary before flushing discoveries. Any
	// notifications beyond that boundary are rediscovered during replay.
	off := max(cp.meta.CarverResumeOffset, cp.engine.CurrentCarverOffset())
	if err := cp.stream.Flush(); err != nil {
		return err
	}
	if result != nil {
		cp.meta.Completed = true
		cp.meta.Files = result.Files
		if cp.meta.Files == nil {
			cp.meta.Files = []*types.RecoveredFile{}
		}
	}
	snap := cp.meta
	snap.CarverResumeOffset = off
	if err := cp.watch.Check(); err != nil {
		return err
	}
	if err := cp.store.Save(snap); err != nil {
		return err
	}
	cp.meta.CarverResumeOffset = off
	return nil
}

func recoverSelected(ctx context.Context, engine *recovery.Engine, opt fileOptions, meta *session.Snapshot, out map[string]any) error {
	var ids []string
	selected := make([]*types.RecoveredFile, 0)
	for _, f := range meta.Files {
		if f != nil && matchesAnyPattern(f.FileName, opt.patterns) {
			ids = append(ids, f.ID)
			selected = append(selected, f)
		}
	}
	out["output"], out["selected"], out["allowSameDisk"] = opt.output, len(ids), opt.recover.AllowSameDisk
	if len(ids) == 0 {
		return errNoMatch
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if opt.command == "recover" {
		meta.Files = selected
		if err := engine.RestoreSelection(ctx, meta); err != nil {
			return err
		}
	}
	stop := context.AfterFunc(ctx, func() { engine.StopRecovery() })
	defer stop()
	lastPct := -1
	cb := recovery.RecoverCallbacks{OnProgress: func(p types.RecoveryProgress) {
		if ctx.Err() != nil {
			engine.StopRecovery()
			return
		}
		if p.Total > 0 && p.Current*100/p.Total > lastPct {
			lastPct = p.Current * 100 / p.Total
			fmt.Fprintf(os.Stderr, "\r[recover] %3d%% (%d/%d)", lastPct, p.Current, p.Total)
		}
	}}
	result, err := engine.RecoverWithOptions(ids, opt.output, opt.recover, cb)
	fmt.Fprintln(os.Stderr)
	if result != nil {
		recordRetryReceipt(result, meta, out)
		result.Records = nil // per-file records are in the manifest
		out["summary"] = result
		out["manifest"] = result.ManifestPath
		if err == nil && (result.Failed > 0 || result.Partial > 0 || result.Skipped > 0) {
			err = errPartial
		}
	}
	return err
}

func scanDiagnostics(engine *recovery.Engine) *targetrecovery.Diagnostics {
	entries := engine.BadSectors()
	const maxSamples = 1024
	d := &targetrecovery.Diagnostics{BadSectorCount: len(entries), BadSectors: append([]disk.BadSector{}, entries[:min(maxSamples, len(entries))]...), Truncated: len(entries) > maxSamples}
	if cache, ok := engine.EncryptedReaderCacheStats(); ok {
		d.EncryptedCache = &cache
	}
	return d
}

package recovery

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/types"
)

// resetSourcesLocked releases only engine-owned resources. ScanWithReader's
// caller owns the original reader, including any underlying physical devices.
func (e *Engine) resetSourcesLocked() {
	e.reader = nil
	e.resilientReader = nil
	e.carverEng = nil
	e.carverStartOffset = 0
	e.cacheStatsReader = nil
	e.ntfsScn = nil
	e.valid = nil
	e.localSourceDir = ""
	e.localFiles = nil
	e.results = nil
	e.lastRecovery = nil
	e.ntfsSources = nil
	e.exfatSources = nil
	e.fatSources = nil
	e.extSources = nil
	e.apfsSources = nil
	e.hfsplusSources = nil
	e.btrfsSources = nil
	e.closeNASSessions()
	e.nasSources = nil
	e.closeIOSSessions()
	e.iosSources = nil
	e.closeAndroidBackups()
	e.androidSources = nil
}

type scanRegistrationKey struct{}

// WithRegistration carries registration through the file-level scan APIs,
// which take a context and individual progress callbacks.
func (cb ScanCallbacks) WithRegistration(parent context.Context) context.Context {
	if cb.OnRegistered == nil {
		return parent
	}
	return context.WithValue(parent, scanRegistrationKey{}, cb.OnRegistered)
}

// beginScan publishes the source, cancellation function and completion signal
// together. File-level scans use the same lifecycle without a block reader.
func (e *Engine) beginScan(parent context.Context, reader disk.DiskReader) (context.Context, func(), error) {
	e.mu.Lock()
	if e.closed || e.scanning || e.recovering || e.previewCount > 0 {
		e.mu.Unlock()
		return nil, nil, fmt.Errorf("引擎已关闭或已有扫描、恢复或预览任务正在进行中")
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	e.resetSourcesLocked()
	e.scanning = true
	e.scanDone = done
	e.scanCancel = cancel
	e.reader = reader
	// Keep access to gap accounting and cache statistics on the scan reader.
	if bound, ok := reader.(*verifiedSource); ok {
		reader = bound.DiskReader
	}
	e.resilientReader, _ = reader.(*disk.ResilientReader)
	e.cacheStatsReader, _ = reader.(cacheStatsProvider)
	e.mu.Unlock()
	if notify, ok := parent.Value(scanRegistrationKey{}).(func()); ok {
		notify()
	}
	return ctx, func() {
		cancel()
		e.mu.Lock()
		e.scanning = false
		e.nextResumeCarverOffset = 0
		e.scanCancel = nil
		close(done)
		e.mu.Unlock()
	}, nil
}

// ScanLocalDirectory indexes ADB copies in the engine before publishing events.
func (e *Engine) ScanLocalDirectory(ctx context.Context, dir, source string, onFound func(*types.RecoveredFile)) error {
	if source != "adb-pull" && source != "local-copy" {
		return fmt.Errorf("不支持的本地来源 %s", source)
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("请选择本地普通目录")
	}
	ctx, finish, err := e.beginScan(ctx, nil)
	if err != nil {
		return err
	}
	defer finish()
	e.SetLocalSource(dir)
	return filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
		modified := info.ModTime()
		f := &types.RecoveredFile{
			Source: source, FileName: d.Name(), OriginalPath: path, Extension: ext, Category: categorizeByExtension(ext),
			ModifiedTime: &modified, Size: info.Size(), SizeHuman: types.FormatSize(info.Size()), Confidence: 1, IsValid: true, Description: "本地副本（" + source + "）",
		}
		e.mu.Lock()
		f.ID = fmt.Sprintf("%s_%d", source, len(e.results)+1)
		if e.localFiles == nil {
			e.localFiles = map[string]os.FileInfo{}
		}
		e.localFiles[f.ID] = info
		e.results = append(e.results, f)
		e.mu.Unlock()
		if onFound != nil {
			onFound(f)
		}
		return nil
	})
}

func (e *Engine) backingPaths() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	switch {
	case e.reader != nil:
		return disk.SourcePaths(e.reader)
	case len(e.iosSessions) > 0 && e.iosSessions[0] != nil && e.iosSessions[0].Backup != nil:
		return []string{e.iosSessions[0].Backup.Root}
	case len(e.androidBackups) > 0 && e.androidBackups[0] != nil:
		return []string{e.androidBackups[0].Path}
	case e.localSourceDir != "":
		return []string{e.localSourceDir}
	case len(e.nasSMBSessions)+len(e.nasNFSSessions) > 0:
		// Remote files do not occupy any local source device.
		return []string{}
	default:
		return nil
	}
}

// ValidateRecoveryTarget checks every backing device, including RAID members.
func (e *Engine) ValidateRecoveryTarget(outputDir string) error {
	return e.validateTarget(outputDir, false)
}

func (e *Engine) validateTarget(outputDir string, allowSameDisk bool) error {
	if strings.TrimSpace(outputDir) == "" {
		return fmt.Errorf("未指定输出目录")
	}
	paths := e.backingPaths()
	if paths == nil {
		return fmt.Errorf("尚未执行扫描，请先扫描后再恢复")
	}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("恢复源磁盘路径为空，请重新扫描后再试")
		}
		if err := disk.ValidateRecoveryTarget(path, outputDir); err != nil {
			if !allowSameDisk {
				return err
			}
			logger.Warn("用户已确认风险，跳过同盘安全检查", "source", path, "output", outputDir, "blocked_reason", err)
		}
	}
	return nil
}

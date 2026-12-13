package appcore

import (
	"fmt"
	"time"

	"data-recovery/internal/recovery"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
)

// LoadLastSession 只读取快照，用户同意恢复后再访问源盘。
func (a *App) LoadLastSession() (*session.Snapshot, error) {
	if a.store == nil {
		return nil, nil
	}
	return a.store.Load()
}

func (a *App) savedScan() (*session.Snapshot, error) {
	snap, err := a.LoadLastSession()
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, fmt.Errorf("未找到可恢复的扫描会话")
	}
	return snap, nil
}

// RestoreLastSession 重新连接数据源、重建文件系统索引后才向前端返回可恢复的文件。
func (a *App) RestoreLastSession() (*session.Snapshot, error) {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.canChangeSource(); err != nil {
		return nil, err
	}
	snap, err := a.savedScan()
	if err != nil {
		return nil, err
	}
	if err := a.engine.RestoreScan(snap); err != nil {
		return nil, err
	}
	snap.Files = a.engine.Results().Files
	a.setScanView(*snap, false)
	return snap, nil
}

func (a *App) DiscardSession() error {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if a.store == nil {
		return nil
	}
	if err := a.canChangeSource(); err != nil {
		return err
	}
	return a.store.Clear()
}

// ResumeLastScan preserves the old checkpoint if source verification fails.
// Filesystem indexes are rebuilt by enumeration, carving resumes at a durable boundary.
func (a *App) ResumeLastScan() error {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.canChangeSource(); err != nil {
		return err
	}
	snap, err := a.savedScan()
	if err != nil {
		return err
	}
	cb, err := recovery.PrepareResume(snap, recovery.ScanCallbacks{})
	if err != nil {
		return err
	}
	return a.launchDiskScan(*snap, cb, true)
}

func (a *App) startScanInternal(path, mode string, forensic bool) error {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.checkRecovery(); err != nil {
		return err
	}
	if err := checkScanMode(mode); err != nil {
		return err
	}
	// Starting another disk scan intentionally supersedes the previous scan.
	// Its terminal event and session write must complete before switching.
	a.stopScanLocked()
	snap := session.Snapshot{DrivePath: path, Mode: mode, IncludeDeletedPartitions: forensic}
	return a.launchDiskScan(snap, recovery.ScanCallbacks{}, false)
}

func (a *App) launchDiskScan(snap session.Snapshot, cb recovery.ScanCallbacks, resume bool) error {
	if err := checkScanMode(snap.Mode); err != nil {
		return err
	}
	switch snap.Mode {
	case "", "auto", "default":
		snap.Mode = string(types.ScanFull)
	}
	run := &scanRun{app: a, meta: snap}
	if a.store != nil {
		run.store = a.store
		if !resume {
			cb.OnSourceFingerprint = func(fp string, err error) error {
				run.meta.SourceFingerprint = fp
				return err
			}
		}
	}
	if resume {
		run.prior = make(map[string]struct{}, len(snap.Files))
		for _, f := range snap.Files {
			if f != nil {
				run.prior[f.ID] = struct{}{}
			}
		}
	}
	run.meta.Completed = false
	run.meta.SavedAt = time.Time{}
	return a.launchScan(run, cb, func(cb recovery.ScanCallbacks) (*types.ScanResult, error) {
		return a.engine.ScanWithOptions(snap.DrivePath, types.ScanOptions{
			Mode: types.ScanMode(snap.Mode), IncludeDeletedPartitions: snap.IncludeDeletedPartitions,
		}, cb)
	})
}

func checkScanMode(mode string) error {
	switch types.ScanMode(mode) {
	case "", "auto", "default", types.ScanQuick, types.ScanDeep, types.ScanFull:
		return nil
	}
	return fmt.Errorf("未知扫描模式: %s", mode)
}

func (run *scanRun) consume(batch []*types.RecoveredFile) error {
	run.app.emitEvent("scan:fileFound", batch)
	if run.store == nil {
		return nil
	}
	if len(run.prior) != 0 {
		// Resuming replays the committed prefix and re-enumerates filesystem
		// entries. Keep their original copy until a complete scan replaces it.
		fresh := make([]*types.RecoveredFile, 0, len(batch))
		for _, f := range batch {
			if _, ok := run.prior[f.ID]; !ok {
				fresh = append(fresh, f)
			}
		}
		batch = fresh
	}
	return run.store.AppendFiles(batch)
}

func (run *scanRun) persistLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			run.checkpoint(nil)
		}
	}
}

// The committed offset is sampled BEFORE the barrier. This guarantees that
// every discovery covered by that offset was delivered to the log first.
func (run *scanRun) checkpoint(result *types.ScanResult) {
	a := run.app
	meta := run.meta
	meta.CarverResumeOffset = max(meta.CarverResumeOffset, a.engine.CurrentCarverOffset())
	a.scanSnapshotMu.Lock()
	meta.Progress = a.scanProgress
	a.scanSnapshotMu.Unlock()
	if result != nil {
		// One full write at completion preserves validation and final sizes.
		// An empty completed result must replace, not inherit, old files.
		meta.Files = result.Files
		if meta.Files == nil {
			meta.Files = []*types.RecoveredFile{}
		}
		meta.Completed = true
	} else if err := run.stream.Flush(); err != nil {
		appLogger.Warn("扫描日志写入失败，保留上一个安全断点", "err", err)
		return
	}
	if err := run.store.Save(meta); err != nil {
		appLogger.Warn("保存会话快照失败", "err", err)
	}
}

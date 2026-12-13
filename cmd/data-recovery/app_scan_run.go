package appcore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"data-recovery/internal/android"
	"data-recovery/internal/disk"
	"data-recovery/internal/ios"
	"data-recovery/internal/recovery"
	"data-recovery/internal/scanevent"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// One stream per scan. Only a reconnectable block source gets a session store.
// No goroutine outlives the terminal event or app-level completion barrier.
type scanRun struct {
	app    *App
	meta   session.Snapshot
	store  *session.Store
	prior  map[string]struct{}
	stream *scanevent.Stream
	stop   chan struct{}
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func (a *App) emitEvent(event string, value any) {
	if !a.headless && a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, event, value)
	}
}

func (a *App) setScanView(meta session.Snapshot, active bool) {
	a.mu.Lock()
	a.currentDrive = types.DriveInfo{Path: meta.DrivePath, Name: meta.DriveLabel}
	a.currentMode = meta.Mode
	defer a.mu.Unlock()
	a.scanSnapshotMu.Lock()
	a.scanFiles = meta.Files
	a.scanProgress = meta.Progress
	a.scanActive = active
	a.scanSnapshotMu.Unlock()
}

func (run *scanRun) begin() {
	if run.store != nil {
		// Start a separate generation even on the same path. A resume carries
		// forward its baseline and recovered log, excluding any torn records.
		initial := run.meta
		if initial.Files == nil {
			initial.Files = []*types.RecoveredFile{}
		}
		if err := run.store.Save(initial); err != nil {
			appLogger.Warn("无法初始化会话，本次扫描不写断点", "err", err)
			run.store = nil
		}
	}
	run.meta.Files = nil
	run.meta.Progress = types.ScanProgress{}
	run.app.setScanView(run.meta, true)
	run.app.emitEvent("scan:started", map[string]any{
		"path": run.meta.DrivePath, "name": run.meta.DriveLabel, "resuming": run.prior != nil,
	})
	run.stream = scanevent.NewStream(run.consume)
	run.stop = make(chan struct{})
	if run.store != nil {
		run.wg.Go(func() { run.persistLoop(run.stop) })
	}
	if run.app.ctx != nil {
		run.wg.Go(func() { run.app.emitScanHeartbeat(run.stop, time.Now()) })
	}
}

func (run *scanRun) progress(p types.ScanProgress) {
	a := run.app
	a.scanSnapshotMu.Lock()
	p = mergeScanProgress(a.scanProgress, p)
	a.scanProgress = p
	a.scanSnapshotMu.Unlock()
	a.emitEvent("scan:progress", p)
}

func (run *scanRun) found(f *types.RecoveredFile) {
	if f == nil {
		return
	}
	a := run.app
	a.scanSnapshotMu.Lock()
	a.scanFiles = append(a.scanFiles, f)
	a.scanSnapshotMu.Unlock()
	run.stream.Add(f)
}

func (run *scanRun) finish(result *types.ScanResult, err error) {
	close(run.stop)
	run.wg.Wait()
	if streamErr := run.stream.Close(); streamErr != nil {
		appLogger.Warn("会话日志写入失败", "err", streamErr)
	}
	if err != nil {
		result = nil
	}
	if run.store != nil {
		run.checkpoint(result)
	}
	a := run.app
	a.scanSnapshotMu.Lock()
	if result != nil {
		a.scanFiles = result.Files
	}
	a.scanActive = false
	a.scanSnapshotMu.Unlock()
	switch {
	case errors.Is(err, ios.ErrEncrypted):
		a.emitEvent("ios:passwordRequired", run.meta.DrivePath)
	case errors.Is(err, android.ErrEncrypted):
		a.emitEvent("android:passwordRequired", run.meta.DrivePath)
	case err != nil:
		appLogger.Warn("扫描出错", "err", err)
		a.emitEvent("scan:error", err.Error())
	default:
		a.emitEvent("scan:completed", result)
	}
}

func (a *App) checkRecovery() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.installing {
		return errUpdateBusy
	}
	if a.wishState.running != nil {
		return fmt.Errorf("存储助手正在执行任务，请先等待或取消")
	}
	if a.surfaceTask.active() {
		if a.surfaceTask.ImportTotal > 0 {
			return fmt.Errorf("正在导入检测记录，请先等待导入结束")
		}
		return fmt.Errorf("正在扫盘，请先停止读测")
	}
	if a.recoveryTask.active() {
		return fmt.Errorf("恢复任务进行中，请先等待恢复结束")
	}
	return nil
}

// Caller holds scanLifecycle, as does launchRecovery until it reserves its task.
func (a *App) canChangeSource() error {
	if err := a.checkRecovery(); err != nil {
		return err
	}
	if a.diskScanDone != nil {
		select {
		case <-a.diskScanDone:
		default:
			return fmt.Errorf("已有扫描任务正在执行，请先停止当前扫描")
		}
	}
	if a.engine.IsScanning() {
		return fmt.Errorf("引擎正在扫描")
	}
	return nil
}

// Wait for registration before releasing scanLifecycle. Stop can cancel
// immediately and an unsuccessful open never replaces the current view.
func (a *App) launchScan(run *scanRun, cb recovery.ScanCallbacks, scan func(recovery.ScanCallbacks) (*types.ScanResult, error)) error {
	if a.headless {
		// One command owns the engine. Wait for the terminal error and never
		// initialise Wails, mutate the desktop session, or emit UI events.
		var stop func() bool
		done := make(chan struct{})
		cb.OnRegistered = func() {
			stop = context.AfterFunc(a.ctx, func() { defer close(done); a.engine.Stop() })
		}
		result, err := scan(cb)
		a.localResult = result
		if stop != nil && !stop() {
			<-done
		}
		if a.ctx.Err() != nil {
			return a.ctx.Err()
		}
		return err
	}
	registered := make(chan error, 1)
	done := make(chan struct{})
	a.diskScanDone, a.scanCancel = done, run.cancel
	go func() {
		defer close(done)
		cb.OnRegistered = func() {
			run.begin()
			registered <- nil
		}
		cb.OnProgress, cb.OnFileFound = run.progress, run.found
		result, err := scan(cb)
		if run.stream == nil {
			if err == nil {
				err = fmt.Errorf("扫描引擎未完成初始化")
			}
			registered <- err
			return
		}
		run.finish(result, err)
	}()
	if err := <-registered; err != nil {
		<-done
		return err
	}
	return nil
}

func (a *App) startVirtualScan(path, mode string, r disk.DiskReader, cleanup func()) error {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.canChangeSource(); err != nil {
		cleanup()
		return err
	}
	if err := checkScanMode(mode); err != nil {
		cleanup()
		return err
	}
	run := &scanRun{app: a, meta: session.Snapshot{DrivePath: path, Mode: mode}}
	return a.launchScan(run, recovery.ScanCallbacks{}, func(cb recovery.ScanCallbacks) (*types.ScanResult, error) {
		defer cleanup()
		return a.engine.ScanWithReader(r, types.ScanMode(mode), cb)
	})
}

// Network shares and mobile backups are file-level scans. Do not write
// credentials, virtual paths or file discoveries into the last disk session.
func (a *App) startFileScan(path, mode string, slot *context.CancelFunc, scan func(context.Context, recovery.ScanCallbacks) error) error {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.canChangeSource(); err != nil {
		return err
	}
	parent := context.Background()
	if a.headless {
		parent = a.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	if slot != nil {
		a.mu.Lock()
		*slot = cancel
		a.mu.Unlock()
	}
	run := &scanRun{app: a, cancel: cancel, meta: session.Snapshot{DrivePath: path, Mode: mode}}
	return a.launchScan(run, recovery.ScanCallbacks{}, func(cb recovery.ScanCallbacks) (*types.ScanResult, error) {
		defer cancel()
		if slot != nil {
			defer func() {
				a.mu.Lock()
				*slot = nil
				a.mu.Unlock()
			}()
		}
		if err := scan(cb.WithRegistration(ctx), cb); err != nil {
			return nil, err
		}
		return a.engine.Results(), nil
	})
}

func (a *App) stopScanLocked() {
	if a.scanCancel != nil {
		a.scanCancel()
		a.scanCancel = nil
	}
	if a.engine.IsScanning() {
		a.engine.Stop()
	}
	if a.diskScanDone != nil {
		<-a.diskScanDone
		a.diskScanDone = nil
	}
}

func (a *App) StopScan() {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	a.stopScanLocked()
}

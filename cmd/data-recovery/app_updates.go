package appcore

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"time"

	"data-recovery/internal/updater"
)

const desktopProduct = "desktop"

var errUpdateBusy = errors.New("正在更新或有任务运行，请等待任务结束")

func UpdateClient(product string) updater.Client {
	return updater.Client{Product: product, Owner: updateRepoOwner, Repo: updateRepoName}
}

func (a *App) ConfirmUpdateHealth() error { return updater.ReportHealthy(desktopProduct) }

// Privileged disk sessions must not read, modify or install updates staged
// by a different user. macOS may also run a downloaded app on a temporary,
// read-only mount. In both cases leave the user's signed state untouched.
func desktopUpdatePause() string {
	exe, _ := os.Executable()
	return updatePauseReason(runtime.GOOS, exe, isUnixRoot())
}

func updatePauseReason(platform, exe string, root bool) string {
	if platform == "darwin" && (strings.Contains(exe, "/AppTranslocation/") || readOnlyMacVolume(exe)) {
		return "mac-location"
	}
	if root {
		return "elevated"
	}
	return ""
}

func (a *App) GetUpdatePauseReason() string { return a.updatePause }

func (a *App) updateUnavailable() error {
	switch a.updatePause {
	case "mac-location":
		return errors.New("请将应用拖到“应用程序”，退出后从那里重新打开")
	case "elevated":
		return errors.New("管理员会话已暂停更新，请退出后以普通用户重新打开")
	}
	return nil
}

func (a *App) applyPendingUpdateOnStartup() bool {
	if a.updatePause != "" {
		return false
	}
	p, err := updater.Settings(desktopProduct)
	if err != nil || !p.Installs() || updater.InHealthCheck() {
		return false
	}
	if staged, err := updater.LoadPendingFor(desktopProduct); err != nil || staged == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err = UpdateClient(desktopProduct).ApplyAutomatic(ctx, false)
	if err != nil {
		appLogger.Warn("已推迟启动更新", "err", err)
	}
	return err == nil
}

func (a *App) GetUpdateStatus() (*updater.UpdateStatus, error) {
	if a.updatePause != "" {
		return &updater.UpdateStatus{Product: desktopProduct, Version: updater.Version, Disabled: true}, nil
	}
	return UpdateClient(desktopProduct).Status()
}

func (a *App) SetUpdateSettings(p updater.Preferences) error {
	if err := a.updateUnavailable(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.installing || a.downloadCancel != nil {
		a.mu.Unlock()
		return errUpdateBusy
	}
	old, err := updater.Settings(desktopProduct)
	if err == nil {
		err = updater.SetSettings(desktopProduct, p)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if old.Channel != p.Channel {
		a.emitEvent("update:cleared", nil)
	}
	select {
	case a.updateWake <- struct{}{}:
	default:
	}
	return nil
}

func (a *App) CheckForUpdate() (*updater.CheckResult, error) {
	if err := a.updateUnavailable(); err != nil {
		return nil, err
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return UpdateClient(desktopProduct).Check(ctx)
}

func (a *App) GetPendingUpdate() (*updater.StagedInfo, error) {
	if a.updatePause != "" {
		return nil, nil
	}
	return updater.Staged(desktopProduct)
}

func (a *App) autoCheckForUpdate(ctx context.Context) {
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-a.updateWake:
		}
		next := a.pollUpdates(ctx)
		if next <= 0 {
			return
		}
		timer.Reset(next)
	}
}

func (a *App) pollUpdates(ctx context.Context) time.Duration {
	if a.updatePause != "" {
		return 0
	}
	const retry = 5 * time.Minute
	p, err := updater.Settings(desktopProduct)
	if err != nil {
		return retry
	}
	next := time.Duration(p.IntervalMinutes) * time.Minute
	if !p.Automatic() || updater.ControlURL == "" && (updateRepoName == "" || updateRepoOwner == "") {
		return next
	}
	if updater.InHealthCheck() || a.updateBusy(false) != nil {
		return retry
	}
	c := UpdateClient(desktopProduct)
	r, err := c.AutomaticCheck(ctx)
	if err != nil {
		appLogger.Warn("检查更新失败", "err", err)
		return next
	}
	current, err := updater.Settings(desktopProduct)
	if err != nil || p != current || !current.Automatic() {
		return next
	}
	if cleared, e := c.DiscardStale(r); e == nil && cleared {
		a.emitEvent("update:cleared", nil)
	}
	a.emitEvent("update:available", r)
	if !r.HasUpdate || !p.Downloads() {
		return next
	}
	if pending, e := a.GetPendingUpdate(); e == nil && pending != nil && pending.Version == r.LatestVersion {
		pending.Required = r.Required
		pending.Rollback = r.Rollback
		a.emitEvent("update:downloaded", pending)
		return next
	}
	if err := a.startDownload(r.LatestVersion, true); err != nil {
		return retry
	}
	return next
}

// Retain the existing Wails ABI, but never delegate package selection to JS.
func (a *App) DownloadUpdate(version, _, _ string, _ int64) error {
	return a.startDownload(version, false)
}

func (a *App) startDownload(version string, automatic bool) error {
	if err := a.updateUnavailable(); err != nil {
		return err
	}
	if _, e := updater.CompareRelease(version, version); e != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx == nil || a.downloadCancel != nil || a.installing || updater.InHealthCheck() {
		return errUpdateBusy
	}
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Hour)
	done := make(chan struct{})
	a.downloadCancel, a.downloadDone, a.downloadVersion = cancel, done, version
	go func() {
		defer cancel()
		c := UpdateClient(desktopProduct)
		stage := c.Stage
		if automatic {
			stage = c.StageAutomatic
		}
		_, err := stage(ctx, version, func(p updater.DownloadProgress) { a.emitEvent("update:downloadProgress", p) })
		var staged *updater.StagedInfo
		if err == nil {
			staged, err = a.GetPendingUpdate()
		}
		a.mu.Lock()
		a.downloadCancel, a.downloadDone, a.downloadVersion = nil, nil, ""
		a.mu.Unlock()
		defer close(done)
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		if err != nil {
			a.emitEvent("update:downloadError", err.Error())
			return
		}
		a.emitEvent("update:downloaded", staged)
	}()
	return nil
}

func (a *App) CancelPendingUpdate() error {
	if err := a.updateUnavailable(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.installing {
		a.mu.Unlock()
		return errUpdateBusy
	}
	done, version := a.downloadDone, a.downloadVersion
	if a.downloadCancel != nil {
		a.downloadCancel()
	}
	a.mu.Unlock()
	if done != nil {
		<-done
	}
	if err := updater.Decline(desktopProduct, version); err != nil {
		return err
	}
	a.emitEvent("update:cleared", nil)
	return nil
}

func (a *App) updateInstalling() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.installing
}

// Reserve installation under the same locks as task registration. Do not
// hold application locks while refreshing signed policy or waiting for IPC.
func (a *App) updateBusy(reserve bool) error {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	a.parallelMu.Lock()
	defer a.parallelMu.Unlock()
	a.ocrMu.Lock()
	defer a.ocrMu.Unlock()
	a.dedupMu.Lock()
	defer a.dedupMu.Unlock()
	if a.parallelDone != nil {
		select {
		case <-a.parallelDone:
		default:
			return errUpdateBusy
		}
	}
	if a.engine == nil || a.ocrCancel != nil || a.dedupCancel != nil || updater.InHealthCheck() {
		return errUpdateBusy
	}
	if e := a.canChangeSource(); e != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.downloadCancel != nil || a.auditCancel != nil || a.diskDumpCancel != nil || a.iosBackupCancel != nil || a.mtpDumpCancel != nil || a.ptpPullCancel != nil || a.mtpPullCancel != nil {
		return errUpdateBusy
	}
	if reserve {
		a.installing = true
	}
	return nil
}

func (a *App) ApplyPendingUpdate() error { return a.installUpdate(false, false) }
func (a *App) RollbackUpdate() error     { return a.installUpdate(false, true) }
func (a *App) ApplyIdleUpdate() error {
	if a.updatePause != "" {
		return nil
	}
	p, e := updater.Settings(desktopProduct)
	if e != nil || !p.Installs() || p.Mode != "idle" {
		return e
	}
	return a.installUpdate(true, false)
}
func (a *App) installUpdate(idle, rollback bool) error {
	if err := a.updateUnavailable(); err != nil {
		return err
	}
	if a.headless || a.ctx == nil {
		return errUpdateBusy
	}
	if e := a.updateBusy(true); e != nil {
		if idle {
			return nil
		}
		return e
	}
	c := UpdateClient(desktopProduct)
	var err error
	switch {
	case rollback:
		err = c.Rollback(a.ctx)
	case idle:
		err = c.ApplyAutomatic(a.ctx, true)
	default:
		err = c.Apply(a.ctx)
	}
	if err == nil {
		a.ConfirmExit()
		return nil
	}
	a.mu.Lock()
	a.installing = false
	a.mu.Unlock()
	if errors.Is(err, updater.ErrPolicyChanged) {
		a.emitEvent("update:cleared", nil)
	}
	if idle && errors.Is(err, updater.ErrNoUpdate) {
		return nil
	}
	return err
}

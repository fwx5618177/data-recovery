package appcore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/recovery"
	"data-recovery/internal/updater"
)

func newUpdateTestApp(t *testing.T) *App {
	t.Helper()
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(k, dir)
	}
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "")
	a := &App{headless: true, ctx: t.Context(), engine: recovery.NewEngine(), updateWake: make(chan struct{}, 1)}
	t.Cleanup(a.engine.Shutdown)
	return a
}

func TestUpdaterReservesTaskLifecycle(t *testing.T) {
	a := newUpdateTestApp(t)
	cancel := func() {}
	for _, slot := range []*context.CancelFunc{&a.auditCancel, &a.downloadCancel, &a.iosBackupCancel, &a.mtpPullCancel, &a.mtpDumpCancel, &a.ptpPullCancel, &a.diskDumpCancel, &a.ocrCancel, &a.dedupCancel} {
		*slot = cancel
		if a.updateBusy(true) == nil || a.installing {
			t.Fatal("accepted update during active work")
		}
		*slot = nil
	}
	a.surfaceTask = &surfaceTask{SurfaceStatus: SurfaceStatus{State: "running", Paused: true}}
	if a.updateBusy(true) == nil {
		t.Fatal("ignored paused surface scan")
	}
	a.surfaceTask = nil
	a.recoveryTask = &recoveryTask{RecoveryTaskStatus: RecoveryTaskStatus{State: "finalizing"}}
	if a.updateBusy(true) == nil {
		t.Fatal("interrupted recovery evidence")
	}
	a.recoveryTask = nil
	a.diskScanDone = make(chan struct{})
	if a.updateBusy(true) == nil {
		t.Fatal("ignored pending checkpoint")
	}
	close(a.diskScanDone)
	_, done, e := a.reserveParallelScan()
	if e != nil {
		t.Fatal(e)
	}
	if a.updateBusy(true) == nil {
		t.Fatal("ignored parallel scan")
	}
	done()
	if e = a.updateBusy(true); e != nil {
		t.Fatal("completed tasks should release reservation", e)
	}
	if !errors.Is(a.checkRecovery(), errUpdateBusy) {
		t.Fatal("scan allowed during installation")
	}
	if _, _, e = a.reserveParallelScan(); e == nil {
		t.Fatal("parallel scan allowed during installation")
	}
	if e = a.DownloadUpdate("v9.0.0", "", "", 0); !errors.Is(e, errUpdateBusy) {
		t.Fatal("download allowed during installation", e)
	}
	if e = a.CancelPendingUpdate(); !errors.Is(e, errUpdateBusy) {
		t.Fatal("cleared active installer", e)
	}
}

func TestDesktopUpdateModesAndProductIsolation(t *testing.T) {
	a := newUpdateTestApp(t)
	initial, e := a.GetUpdateStatus()
	if e != nil || initial.Settings.Mode != "silent" || initial.Settings.IntervalMinutes != 360 {
		t.Fatal(initial, e)
	}
	p := updater.Preferences{Mode: "notify", Channel: "beta", IntervalMinutes: 30}
	if err := a.SetUpdateSettings(p); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.updateWake:
	default:
		t.Fatal("did not refresh schedule")
	}
	other, e := updater.Status("cli")
	if e != nil || other.Settings.Mode != "off" || other.DeviceID == initial.DeviceID {
		t.Fatal(other, e)
	}
	if a.applyPendingUpdateOnStartup() || a.ApplyIdleUpdate() != nil {
		t.Fatal("notify mode silently installed")
	}
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "1")
	if d := a.pollUpdates(a.ctx); d != 30*time.Minute {
		t.Fatal("interval", d)
	}
	if e = a.DownloadUpdate("../../fake", "http://invalid", "invalid.exe", 1); e == nil {
		t.Fatal("accepted untrusted version")
	}
	p.Mode = "invalid"
	if e = a.SetUpdateSettings(p); e == nil {
		t.Fatal("accepted invalid mode")
	}
	s, e := a.GetUpdateStatus()
	if e != nil || s.Settings.Mode != "notify" || !s.Disabled || s.DeviceID != initial.DeviceID {
		t.Fatal(s, e)
	}
}

func TestDesktopUpdatePause(t *testing.T) {
	for _, tc := range []struct {
		platform, path string
		root           bool
		want           string
	}{
		{"darwin", "/Applications/DataRecovery.app/Contents/MacOS/DataRecovery", false, ""},
		{"darwin", "/private/var/folders/foo/T/AppTranslocation/id/d/DataRecovery.app/Contents/MacOS/DataRecovery", false, "mac-location"},
		{"darwin", "/private/var/folders/foo/T/AppTranslocation/id/d/DataRecovery.app/Contents/MacOS/DataRecovery", true, "mac-location"},
		{"darwin", "/Applications/DataRecovery.app/Contents/MacOS/DataRecovery", true, "elevated"},
		{"linux", "/opt/DataRecovery", true, "elevated"},
		{"windows", "DataRecovery.exe", false, ""},
	} {
		if got := updatePauseReason(tc.platform, tc.path, tc.root); got != tc.want {
			t.Errorf("%v got %q", tc, got)
		}
	}
	for _, reason := range []string{"mac-location", "elevated"} {
		a := newUpdateTestApp(t)
		a.updatePause = reason
		if a.applyPendingUpdateOnStartup() || a.pollUpdates(a.ctx) != 0 {
			t.Fatal("scheduled updates while paused")
		}
		if a.GetUpdatePauseReason() != reason {
			t.Fatal("missing guidance")
		}
		if pending, err := a.GetPendingUpdate(); pending != nil || err != nil {
			t.Fatal("spurious warning", pending, err)
		}
		if err := a.ApplyIdleUpdate(); err != nil {
			t.Fatal(err)
		}
		if _, err := a.CheckForUpdate(); err == nil {
			t.Fatal("checked while paused")
		}
		if err := a.DownloadUpdate("v9.0.0", "", "", 0); err == nil {
			t.Fatal("download while paused")
		}
		if err := a.CancelPendingUpdate(); err == nil {
			t.Fatal("cleared while paused")
		}
		status, err := a.GetUpdateStatus()
		if err != nil || !status.Disabled {
			t.Fatal("expected disabled status")
		}
		dir, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = os.Lstat(filepath.Join(dir, "data-recovery", "updates-v2")); !os.IsNotExist(err) {
			t.Fatal("paused update accessed user state", err)
		}
	}
}

func TestUpdatePauseDoesNotHideUntrustedUserPath(t *testing.T) {
	a := newUpdateTestApp(t)
	for _, key := range []string{"XDG_CONFIG_HOME", "HOME", "APPDATA", "USERPROFILE"} {
		t.Setenv(key, "relative")
	}
	if p, err := a.GetPendingUpdate(); p != nil || err == nil || !strings.Contains(err.Error(), "UPDATE_UNSAFE_PATH") {
		t.Fatal("untrusted state must still fail in a normal session", err)
	}
}

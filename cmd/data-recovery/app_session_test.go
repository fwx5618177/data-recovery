package appcore

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/recovery"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
)

func checkSession(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func appWithStore(t *testing.T, dir string) *App {
	t.Helper()
	store, err := session.NewStoreInDir(dir)
	checkSession(t, err)
	a := &App{engine: recovery.NewEngine(), store: store}
	t.Cleanup(func() { a.StopScan(); a.engine.Shutdown() })
	return a
}

func waitScan(t *testing.T, a *App) {
	t.Helper()
	select {
	case <-a.diskScanDone:
	case <-time.After(10 * time.Second):
		t.Fatal("scan did not reach the terminal event")
	}
}

func TestAppDiskSessionAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	a := appWithStore(t, dir)
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	entry, err := w.Create("sample.txt")
	checkSession(t, err)
	_, err = entry.Write([]byte("session A"))
	checkSession(t, err)
	checkSession(t, w.Close())
	img := make([]byte, 4<<20)
	copy(img, archive.Bytes())
	copy(img[4096:], archive.Bytes())
	path := filepath.Join(t.TempDir(), "drive.img")
	checkSession(t, os.WriteFile(path, img, 0600))
	checkSession(t, a.StartScanWithOptions(path, "deep", true))
	waitScan(t, a)
	snap, err := a.LoadLastSession()
	checkSession(t, err)
	if snap == nil || !snap.Completed || !snap.IncludeDeletedPartitions || snap.SourceFingerprint == "" || len(snap.Files) != 2 {
		t.Fatalf("missing completed disk session %+v", snap)
	}
	a.engine.Shutdown()
	next := appWithStore(t, dir)
	snap, err = next.RestoreLastSession()
	checkSession(t, err)
	b, err := next.ReadFilePreview("carve_0", archive.Len())
	checkSession(t, err)
	if !bytes.Equal(b, archive.Bytes()) {
		t.Fatal("preview is not from the original scan")
	}
	snap.Completed = false
	snap.CarverResumeOffset = 4096
	checkSession(t, next.store.Save(*snap))
	checkSession(t, next.ResumeLastScan())
	waitScan(t, next)
	after, err := next.LoadLastSession()
	checkSession(t, err)
	if !after.Completed || !after.IncludeDeletedPartitions || len(after.Files) != 2 || after.CarverResumeOffset != int64(len(img)) {
		t.Fatalf("bad resume %+v", after)
	}
	// Mobile file scans must not leak into the last disk log.
	dirCopy := t.TempDir()
	checkSession(t, os.WriteFile(filepath.Join(dirCopy, "other.txt"), []byte("other"), 0600))
	checkSession(t, next.enumerateLocalAsRecovered(dirCopy, "adb-pull", "full"))
	waitScan(t, next)
	if files := next.GetScanResults().Files; len(files) != 1 || files[0].Source != "adb-pull" {
		t.Fatalf("bad local results %+v", files)
	}
	after, err = next.LoadLastSession()
	checkSession(t, err)
	if len(after.Files) != 2 || after.DrivePath != path || after.Files[0].Source != "carver" {
		t.Fatal("transient scan polluted disk session")
	}
	img[0]++
	checkSession(t, os.WriteFile(path, img, 0600))
	if _, err = next.RestoreLastSession(); err == nil {
		t.Fatal("restored changed source")
	}
	if next.ResumeLastScan() == nil {
		t.Fatal("resumed changed source")
	}
	if next.StartScan(path+".missing", "deep") == nil {
		t.Fatal("accepted absent source")
	}
	after, err = next.LoadLastSession()
	checkSession(t, err)
	if after == nil || len(after.Files) != 2 || next.GetScanResults().Files[0].Source != "adb-pull" {
		t.Fatal("failed switch discarded prior results")
	}
	// An explicit new scan of the same path starts a fresh generation.
	checkSession(t, os.WriteFile(path, make([]byte, len(img)), 0600))
	checkSession(t, next.StartScan(path, "deep"))
	waitScan(t, next)
	after, err = next.LoadLastSession()
	checkSession(t, err)
	if len(after.Files) != 0 || !after.Completed {
		t.Fatalf("stale discoveries %+v", after)
	}
}

func TestAppSourceReservationsAndStop(t *testing.T) {
	a := appWithStore(t, t.TempDir())
	a.recoveryTask = &recoveryTask{RecoveryTaskStatus: RecoveryTaskStatus{State: "running"}}
	if a.enumerateLocalAsRecovered(t.TempDir(), "adb-pull", "full") == nil || a.DiscardSession() == nil {
		t.Fatal("active recovery did not prevent source switch")
	}
	a.recoveryTask = nil
	entered := make(chan struct{})
	dir := t.TempDir()
	checkSession(t, os.WriteFile(filepath.Join(dir, "last"), []byte("x"), 0600))
	checkSession(t, a.startFileScan(dir, "full", nil, func(ctx context.Context, cb recovery.ScanCallbacks) error {
		return a.engine.ScanLocalDirectory(ctx, dir, "adb-pull", func(f *types.RecoveredFile) {
			close(entered)
			<-ctx.Done()
			cb.OnFileFound(f)
		})
	}))
	<-entered
	if a.DiscardSession() == nil || a.enumerateLocalAsRecovered(t.TempDir(), "adb-pull", "full") == nil {
		t.Fatal("overlapping scan allowed")
	}
	a.StopScan()
	if a.scanActive || len(a.scanFiles) != 1 || a.scanFiles[0].FileName != "last" {
		t.Fatal("StopScan did not join all callbacks")
	}
}

func TestAppInterruptedCheckpointRetainsPriorPrefix(t *testing.T) {
	a := appWithStore(t, t.TempDir())
	meta := session.Snapshot{DrivePath: "sample.img", Mode: "deep", CarverResumeOffset: 4096, SourceFingerprint: "test"}
	snap := meta
	snap.Files = []*types.RecoveredFile{{ID: "prior"}}
	checkSession(t, a.store.Save(snap))
	run := &scanRun{app: a, store: a.store, meta: snap, prior: map[string]struct{}{"prior": {}}}
	run.begin()
	run.found(&types.RecoveredFile{ID: "prior"})
	run.found(&types.RecoveredFile{ID: "pending"})
	run.finish(nil, context.Canceled)
	got, err := a.LoadLastSession()
	checkSession(t, err)
	if got == nil || got.Completed || len(got.Files) != 2 || got.Files[1].ID != "pending" || got.CarverResumeOffset != 4096 {
		t.Fatalf("lost files across interrupt %+v", got)
	}
}

package appcore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSurfaceImportIsOfflineAndKeepsSuccessfulFiles(t *testing.T) {
	a, req := surfaceFixture(t)
	input := t.TempDir()
	hd := filepath.Join(input, "hd.txt")
	victoria := filepath.Join(input, "victoria.json")
	invalid := filepath.Join(input, "broken.log")
	checkSession(t, os.WriteFile(hd, []byte("HD Tune Pro: DEMO Error Scan\nDamaged Blocks: 0.0 %\n"), 0600))
	checkSession(t, os.WriteFile(victoria, []byte(`{"tool":"Victoria","serial":"DEMO-B","errors":1}`), 0600))
	checkSession(t, os.WriteFile(invalid, []byte("unrecognized"), 0600))
	checkSession(t, os.Remove(req.Source))

	if _, err := a.startSurfaceImport([]string{hd}, "relative", false); err == nil {
		t.Fatal("relative report location accepted")
	}
	if _, err := a.startSurfaceImport(make([]string, 257), req.Output, false); err == nil {
		t.Fatal("oversized batch accepted")
	}
	initial, err := a.startSurfaceImport([]string{hd, invalid, victoria}, req.Output, false)
	checkSession(t, err)
	if initial.ImportTotal != 3 || initial.State != "running" || initial.Request.Source != "" {
		t.Fatalf("bad import request: %+v", initial)
	}
	status := awaitSurface(t, a)
	if status.State != "failed" || status.Imported != 2 || status.Result != nil || status.Report == "" ||
		!strings.Contains(status.Error, "broken.log") || filepath.Dir(status.Directory) != req.Output {
		t.Fatalf("bad partial import: %+v", status)
	}
	for _, name := range []string{"index.json", "summary.html", "001/external.json", "002/original.bin", "003/external.json"} {
		if surfaceFile(status.Directory, name) == "" {
			t.Errorf("missing %s", name)
		}
	}
	if _, err = a.LoadSurfaceReport(filepath.Join(status.Directory, "001", "external.json")); err == nil {
		t.Fatal("external record accepted as a native grade")
	}
	if a.OpenSurfaceReport(status.ID, true) == nil {
		t.Fatal("missing PDF accepted")
	}
	_, err = a.startSurfaceImport([]string{hd, victoria}, req.Output, false)
	checkSession(t, err)
	next := awaitSurface(t, a)
	if next.State != "completed" || next.Imported != 2 || next.Directory == status.Directory || next.Report == "" ||
		next.Request.Output != req.Output || a.OpenSurfaceReport(status.ID, false) == nil {
		t.Fatalf("bad complete import: %+v", next)
	}
	checkSession(t, os.WriteFile(next.Report, []byte("modified"), 0600))
	if err = a.OpenSurfaceReport(next.ID, false); err == nil || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("modified report was not rejected before opening: %v", err)
	}
}

func TestSurfaceImportExcludesReadsAndCannotPause(t *testing.T) {
	a, req := surfaceFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &surfaceTask{
		SurfaceStatus: SurfaceStatus{ID: "current", State: "running"},
		cancel:        cancel, done: make(chan struct{}),
	}
	defer close(task.done)
	a.surfaceTask = task
	if _, err := a.startSurfaceImport([]string{req.Source}, req.Output, false); err == nil {
		t.Fatal("import started during disk scan")
	}
	task.ImportTotal = 1
	if _, err := a.StartSurfaceTask(req); err == nil {
		t.Fatal("disk scan started during import")
	}
	if a.PauseSurfaceTask(task.ID, true) == nil {
		t.Fatal("import should not expose read controls")
	}
	a.StopSurfaceTask(task.ID)
	if ctx.Err() == nil || a.GetSurfaceTask().State != "stopping" {
		t.Fatal("import cancellation ignored")
	}
}

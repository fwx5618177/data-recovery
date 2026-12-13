package appcore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSurfaceAuditIndependentOfImage(t *testing.T) {
	a, req := surfaceFixture(t)
	if _, err := a.AuditSurfaceBatch("", ""); err == nil {
		t.Fatal("no current task")
	}
	if _, err := a.StartSurfaceTask(req); err != nil {
		t.Fatal(err)
	}
	s := awaitSurface(t, a)
	if e := os.Rename(req.Source, req.Source+".off"); e != nil {
		t.Fatal(e)
	}
	v, e := a.AuditSurfaceBatch("", "")
	if e != nil || v.Pinned || v.FileCount == 0 {
		t.Fatal(v, e)
	}
	v, e = a.AuditSurfaceBatch(filepath.Dir(s.Directory), v.Digest)
	if e != nil || !v.Pinned {
		t.Fatal(v, e)
	}
	if e = os.WriteFile(filepath.Join(s.Directory, "report.html"), []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = a.AuditSurfaceBatch("", v.Digest); e == nil {
		t.Fatal("accepted a modified report")
	}
}

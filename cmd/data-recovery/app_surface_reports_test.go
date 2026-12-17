package appcore

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/disk"
	"data-recovery/internal/surfaceimport"
)

func TestSurfaceHealthPreview(t *testing.T) {
	h := disk.SmartHealth{Available: true, Healthy: true, Serial: "00000000", Attributes: []disk.SmartAttribute{{ID: 197, Raw: 1}}}
	got := healthForPreview(h)
	if got.Serial != "" || got.Healthy || !got.Available || !h.Healthy || h.Serial == "" {
		t.Fatal("invalid identity or ATA warning escaped preflight", got)
	}
	h = disk.SmartHealth{Serial: "USB-123"}
	if got := healthForPreview(h); got.Serial != h.Serial || got.Available {
		t.Fatal("identity-only device lost", got)
	}
}

func TestSurfaceScreenshotsAndHistory(t *testing.T) {
	a, req := surfaceFixture(t)
	path := filepath.Join(t.TempDir(), "HD Tune & Victoria.png")
	var img bytes.Buffer
	pixels := image.NewRGBA(image.Rect(0, 0, 48, 32))
	for i := 0; i < len(pixels.Pix); i += 4 {
		pixels.Pix[i] = byte(i / 4)
		pixels.Pix[i+3] = 255
	}
	checkSession(t, png.Encode(&img, pixels))
	checkSession(t, os.WriteFile(path, img.Bytes(), 0600))
	var second bytes.Buffer
	checkSession(t, jpeg.Encode(&second, pixels, nil))
	jpg := filepath.Join(t.TempDir(), "Victoria 复测.jpg")
	checkSession(t, os.WriteFile(jpg, second.Bytes(), 0600))
	shots, err := surfaceimport.PrepareScreenshots([]string{path, jpg})
	checkSession(t, err)
	checkSession(t, os.WriteFile(path, []byte("<script>"), 0600))
	if _, err = surfaceimport.PrepareScreenshots([]string{path}); err == nil {
		t.Fatal("accepted invalid screenshot")
	}
	if _, err = surfaceimport.PrepareScreenshots(make([]string, 9)); err == nil {
		t.Fatal("missing limit")
	}
	_, err = a.startSurfaceTask(req, shots)
	checkSession(t, err)
	s := awaitSurface(t, a)
	if s.State != "completed" || s.ScreenshotCount != 2 {
		t.Fatalf("status %+v", s)
	}
	html, err := os.ReadFile(s.Report)
	checkSession(t, err)
	for _, want := range []string{"<img", "data:image/png;base64,iVBOR", "HD Tune &amp; Victoria.png", "Victoria 复测.jpg", "SHA-256", "未经核实"} {
		if !bytes.Contains(html, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	if bytes.Count(html, []byte("data:image/png;base64,")) != 2 {
		t.Fatal("both PNG and JPEG must be embedded")
	}
	if bytes.Contains(html, []byte("ZgotmplZ")) {
		t.Fatal("blocked image")
	}
	original, err := os.ReadFile(filepath.Join(s.Directory, "report.html"))
	checkSession(t, err)
	if bytes.Contains(original, []byte("data:image/png")) {
		t.Fatal("native audit report changed")
	}
	_, err = a.AuditSurfaceBatch("", "")
	checkSession(t, err)
	if output := os.Getenv("DR_TEST_ILLUSTRATED_PDF"); output != "" {
		dir, err := a.ExportSurfaceReport(filepath.Join(s.Directory, "result.json"), output, true)
		checkSession(t, err)
		t.Logf("PDF: %s", filepath.Join(dir, illustratedName+".pdf"))
	}
	result := filepath.Join(s.Directory, "result.json")
	reexport, err := a.ExportSurfaceReport(result, t.TempDir(), false)
	checkSession(t, err)
	copyHTML, err := os.ReadFile(filepath.Join(reexport, illustratedName+".html"))
	checkSession(t, err)
	if !bytes.Equal(copyHTML, html) {
		t.Fatal("history export did not preserve the original image, name and digest")
	}
	for _, bad := range [][]byte{
		bytes.Replace(html, []byte("iVBOR"), []byte("bogus"), 1),
		bytes.Replace(html, []byte("HD Tune &amp; Victoria"), []byte("other"), 1),
		append(bytes.Clone(html), []byte("<script>bad()</script>")...),
		[]byte("replaced"),
	} {
		checkSession(t, os.WriteFile(s.Report, bad, 0600))
		if _, err := a.ExportSurfaceReport(result, t.TempDir(), false); err == nil {
			t.Fatal("did not reject modified illustrated report")
		}
	}
	if err := a.OpenSurfaceReport(s.ID, false); err == nil {
		t.Fatal("opened modified report")
	}
	checkSession(t, os.WriteFile(s.Report, html, 0600))
	history, err := a.ListSurfaceHistory(req.Output)
	checkSession(t, err)
	if len(history) != 1 || history[0].Source != s.Result.Source || !history[0].Screenshots {
		t.Fatalf("history %+v", history)
	}
	dir, err := exportIllustrated(context.Background(), history[0].ResultPath, req.Output, false, shots)
	checkSession(t, err)
	if !strings.HasPrefix(dir, req.Output) || dir == s.Directory {
		t.Fatal("export overwrote original")
	}
	history, err = a.ListSurfaceHistory(req.Output)
	checkSession(t, err)
	if len(history) != 2 {
		t.Fatalf("expected both reports, got %+v", history)
	}
}

func TestSurfaceHistoryBatchImportAndUntrustedFiles(t *testing.T) {
	a, req := surfaceFixture(t)
	second := filepath.Join(t.TempDir(), "second.img")
	checkSession(t, os.WriteFile(second, bytes.Repeat([]byte{4}, 10000), 0600))
	req.Targets = []SurfaceTarget{{Source: req.Source}, {Source: second}}
	req.Source = ""
	req.Jobs = 2
	_, err := a.StartSurfaceTask(req)
	checkSession(t, err)
	batch := awaitSurface(t, a)
	if batch.State != "completed" {
		t.Fatalf("batch %+v", batch)
	}
	items, err := a.ListSurfaceHistory(batch.Directory)
	checkSession(t, err)
	if len(items) != 2 || items[0].Source == items[1].Source {
		t.Fatal(items)
	}
	for _, p := range []string{"surface-invalid", "surface-unrelated"} {
		checkSession(t, os.Mkdir(filepath.Join(req.Output, p), 0700))
	}
	checkSession(t, os.WriteFile(filepath.Join(req.Output, "surface-invalid", "result.json"), []byte("{}"), 0600))
	if err := os.Symlink(batch.Directory, filepath.Join(req.Output, "surface-link")); err != nil {
		t.Log(err)
	}
	hd := filepath.Join(t.TempDir(), "hd.txt")
	checkSession(t, os.WriteFile(hd, []byte("HD Tune Pro: DEMO Error Scan\nDamaged Blocks: 0.0 %\n"), 0600))
	_, err = a.startSurfaceImport([]string{hd}, req.Output, false)
	checkSession(t, err)
	imported := awaitSurface(t, a)
	items, err = a.ListSurfaceHistory(req.Output)
	checkSession(t, err)
	if len(items) != 3 {
		t.Fatalf("want two drives and one import, got %+v", items)
	}
	var external bool
	for _, item := range items {
		if item.External {
			external = true
			if item.Report != imported.Report || item.Grade != "" || item.ResultPath != "" {
				t.Fatal(item)
			}
		}
	}
	if !external {
		t.Fatal("missing imported report")
	}
	if err := a.OpenArchivedSurfaceImport(imported.Directory, "", false); err == nil {
		t.Fatal("missing pin accepted")
	}
	checkSession(t, os.WriteFile(imported.Report, []byte("changed"), 0600))
	if err := a.OpenArchivedSurfaceImport(imported.Directory, imported.IndexSHA256, false); err == nil {
		t.Fatal("modified HTML accepted")
	}
	if _, err = a.ListSurfaceHistory("relative"); err == nil {
		t.Fatal("relative path accepted")
	}
}

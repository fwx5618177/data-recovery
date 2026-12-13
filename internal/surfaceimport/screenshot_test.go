package surfaceimport

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shotFixture(t *testing.T, jpegFormat bool) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 43, 21))
	im.Set(3, 8, color.NRGBA{R: 10, G: 80, B: 250, A: 255})
	var buf bytes.Buffer
	var err error
	if jpegFormat {
		err = jpeg.Encode(&buf, im, nil)
	} else {
		err = png.Encode(&buf, im)
	}
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func archiveInput(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestArchiveScreenshotsWithExplicitAssociation(t *testing.T) {
	root := t.TempDir()
	sources := [][]byte{[]byte(exampleHD), shotFixture(t, false), shotFixture(t, true)}
	files := []string{
		archiveInput(t, root, "HD.txt", sources[0]),
		archiveInput(t, filepath.Join(root, "one"), "same.bin", sources[1]),
		archiveInput(t, filepath.Join(root, "two"), "same.bin", sources[2]),
	}
	out := filepath.Join(root, "archive")
	b, err := Run(t.Context(), Options{Output: out, Files: files, Attachments: map[int]int{2: 1}, Native: []string{native(t, root)}})
	if err != nil || b == nil || len(b.Items) != 3 || b.HTMLSHA256 == "" || b.IndexSHA256 == "" || len(b.Items[0].Native) != 1 {
		t.Fatal(err, b)
	}
	for i, it := range b.Items {
		raw, err := os.ReadFile(filepath.Join(it.Directory, "original.bin"))
		if err != nil || !bytes.Equal(raw, sources[i]) || it.SHA256 != fmt.Sprintf("%x", sha256.Sum256(sources[i])) {
			t.Fatal(i, err)
		}
		if i == 0 {
			continue
		}
		s := it.Screenshot
		if s == nil || s.Provenance != "user-supplied-unverified" || s.Width != 43 || s.Height != 21 || s.RelatedRecord != map[int]int{1: 1}[i] || it.Data.ToolBasis != "unverified" || it.Data.Serial != "" || it.Data.Errors != nil || len(it.Native) != 0 {
			t.Fatal(i, it, s)
		}
		img, err := os.ReadFile(filepath.Join(it.Directory, "view.png"))
		if err != nil || s.PreviewSHA256 != fmt.Sprintf("%x", sha256.Sum256(img)) {
			t.Fatal(err, s)
		}
		original, _, e := image.Decode(bytes.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		preview, e := png.Decode(bytes.NewReader(img))
		if e != nil || original.Bounds() != preview.Bounds() {
			t.Fatal(e)
		}
		if color.NRGBAModel.Convert(original.At(3, 8)) != color.NRGBAModel.Convert(preview.At(3, 8)) {
			t.Fatal("decoded pixel changed")
		}
	}
	html, err := os.ReadFile(filepath.Join(out, "summary.html"))
	if err != nil || !bytes.Contains(html, []byte("手动关联至第 1 项")) || !bytes.Contains(html, []byte("未经核实")) || bytes.Count(html, []byte("<img ")) != 2 || !bytes.Contains(html, []byte(`src="003/view.png"`)) || bytes.Contains(html, []byte(root)) {
		t.Fatal(err, string(html))
	}
	moved := filepath.Join(root, "moved")
	if err = os.Rename(out, moved); err != nil {
		t.Fatal(err)
	}
	v, err := Verify(moved, strings.ToUpper(b.IndexSHA256))
	if err != nil || !v.Intact || !v.Pinned || v.CheckedFiles != 10 || v.ImportStatus != "complete" {
		t.Fatal(err, v)
	}
	v, err = Verify(moved, "")
	if err != nil || v.Pinned || !v.Intact {
		t.Fatal(err, v)
	}
}

func TestArchiveScreenshotAloneAndTamper(t *testing.T) {
	root := t.TempDir()
	f := archiveInput(t, root, "screen.jpg", shotFixture(t, true))
	b, err := Run(t.Context(), Options{Output: filepath.Join(root, "out"), Format: "victoria", Files: []string{f}})
	if err != nil || b.Items[0].Data.ToolBasis != "specified" || b.Items[0].Data.Tool != "Victoria" {
		t.Fatal(err, b)
	}
	if _, err = Verify(b.Output, strings.Repeat("f", 64)); err == nil {
		t.Fatal("ignored independent digest")
	}
	if _, err = Verify(b.Output, "bad"); err == nil {
		t.Fatal("ignored invalid digest")
	}
	for _, name := range []string{"001/view.png", "001/original.bin", "001/external.json", "summary.html", "index.json"} {
		path := filepath.Join(b.Output, name)
		orig, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		archiveInput(t, b.Output, name, append(append([]byte{}, orig...), 0))
		v, err := Verify(b.Output, b.IndexSHA256)
		if err == nil || v == nil || v.Intact || len(v.Problems) == 0 {
			t.Fatalf("undetected change %s %+v %v", name, v, err)
		}
		archiveInput(t, b.Output, name, orig)
	}
	archiveInput(t, b.Output, "summary.pdf", []byte("unregistered"))
	if _, e := Verify(b.Output, b.IndexSHA256); e == nil {
		t.Fatal("unexpected PDF accepted")
	}
}

func TestArchiveRejectLinks(t *testing.T) {
	root := t.TempDir()
	f := archiveInput(t, root, "hd.txt", []byte(exampleHD))
	b, e := Run(t.Context(), Options{Output: filepath.Join(root, "out"), Files: []string{f}})
	if e != nil {
		t.Fatal(e)
	}
	folder := filepath.Join(b.Output, "001")
	if e = os.Rename(folder, folder+".original"); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(folder+".original", folder); e != nil {
		t.Skip("symlink unavailable")
	}
	if _, e = Verify(b.Output, b.IndexSHA256); e == nil {
		t.Fatal("linked folder accepted")
	}
	if e = os.Remove(folder); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(folder+".original", folder); e != nil {
		t.Fatal(e)
	}
	copy := filepath.Join(folder, "original.bin")
	if e = os.Remove(copy); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(f, copy); e != nil {
		t.Fatal(e)
	}
	if _, e = Verify(b.Output, b.IndexSHA256); e == nil {
		t.Fatal("linked file accepted")
	}
}

func TestRejectUnsafeScreenshots(t *testing.T) {
	root := t.TempDir()
	big := shotFixture(t, false)
	binary.BigEndian.PutUint32(big[16:20], maxSide+1)
	binary.BigEndian.PutUint32(big[29:33], crc32.ChecksumIEEE(big[12:29]))
	pngData := shotFixture(t, false)
	animated := append([]byte{}, pngData[:33]...)
	animated = append(animated, []byte("\x00\x00\x00\x00acTL\x00\x00\x00\x00")...)
	animated = append(animated, pngData[33:]...)
	for n, bad := range [][]byte{[]byte(exampleHD), []byte("<svg onload='evil()'/>"), big, animated, pngData[:len(pngData)-4], {255, 216, 255, 217}} {
		file := archiveInput(t, root, fmt.Sprintf("%d.png", n), bad)
		b, err := Run(t.Context(), Options{Output: file + ".out", Files: []string{file}})
		if err == nil || b.Status != "failed" || b.Items[0].Screenshot != nil || b.Items[0].Data != nil {
			t.Fatal(n, b)
		}
		if _, e := os.Stat(filepath.Join(b.Items[0].Directory, "view.png")); !os.IsNotExist(e) {
			t.Fatal("generated preview for rejected screenshot", n, e)
		}
	}
	budget := int64(1)
	if _, e := readScreenshot(pngData, root, &budget); e == nil {
		t.Fatal("bypassed batch limit")
	}
	file := archiveInput(t, root, "demo.png", pngData)
	if _, e := Run(t.Context(), Options{Output: file + ".invalid", Files: []string{file}, Attachments: map[int]int{1: 2}}); e == nil {
		t.Fatal("out-of-range association accepted")
	}
	if _, e := Run(t.Context(), Options{Output: file + ".invalid2", Files: []string{file, file}, Attachments: map[int]int{2: 1}}); e == nil {
		t.Fatal("image-to-image association accepted")
	}
}

func TestScreenshotNameCannotInjectHTML(t *testing.T) {
	var html bytes.Buffer
	b := &Batch{Items: []Item{{File: `"><script>alert(1)</script>`, Screenshot: &Screenshot{Width: 100, Height: 200}}}}
	if err := report.Execute(&html, b); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html.String(), "<script>") || !strings.Contains(html.String(), `src="001/view.png"`) || strings.Contains(html.String(), "ZgotmplZ") {
		t.Fatal(html.String())
	}
}

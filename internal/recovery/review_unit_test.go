package recovery

import (
	"archive/tar"
	"bytes"
	"context"
	"data-recovery/internal/apfs"
	"data-recovery/internal/btrfs"
	"data-recovery/internal/disk"
	"data-recovery/internal/ntfs"
	"data-recovery/internal/types"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Inject a result to isolate the reader requirement from the separate indexing issue.
func TestReviewLocal(t *testing.T) {
	e := NewEngine()
	dir := t.TempDir()
	out := t.TempDir()
	e.SetLocalSource(dir)
	if err := e.ValidateRecoveryTarget(out); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	e.results = []*types.RecoveredFile{{ID: "adb-pull_1", Source: "adb-pull", Size: 1, Extension: "txt", FileName: "a.txt", OriginalPath: path}}
	r, err := e.Recover([]string{"adb-pull_1"}, out, RecoverCallbacks{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Succeeded != 1 {
		t.Fatal(r)
	}
}

// Model the reader and cached metadata after the scan has closed the underlying image.
func TestReviewAPFS(t *testing.T) {
	e := NewEngine()
	dir := t.TempDir()
	want := bytes.Repeat([]byte{0x41}, 512)
	path := filepath.Join(dir, "a.img")
	if err := os.WriteFile(path, bytes.Repeat(want, 4), 0600); err != nil {
		t.Fatal(err)
	}
	base := disk.NewReader(path)
	if err := base.Open(); err != nil {
		t.Fatal(err)
	}
	e.reader = disk.NewResilientReader(disk.NewTimeoutReader(base, 0), 512, 0)
	if err := base.Close(); err != nil {
		t.Fatal(err)
	}
	e.results = []*types.RecoveredFile{{ID: "a", Source: "apfs", Size: 512, Extension: "txt", FileName: "a.txt", IsValid: false, Confidence: 0.0}}
	e.apfsSources = map[string]apfsRecoverySource{"a": {BlockSize: 512, LogicalSize: 512, Extents: []apfs.FileExtentRecord{{Length: 512, PhysicalBlock: 1}}}}
	r, err := e.Recover([]string{"a"}, t.TempDir(), RecoverCallbacks{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Succeeded != 1 {
		t.Fatal(r)
	}
	got, err := os.ReadFile(r.Records[0].OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("succeeded=%d, len=%d, isAllZero=%v, first=%x expected=%x", r.Succeeded, len(got), bytes.Equal(got, make([]byte, 512)), got[:min(len(got), 8)], want[:8])
	}
}

type delayed struct {
	disk.DiskReader
	gate, done chan struct{}
}

func (d *delayed) ReadAt(p []byte, o int64) (int, error) {
	<-d.gate
	p[0] = 'A'
	close(d.done)
	return 1, nil
}

func TestReviewTimeout(t *testing.T) {
	d := &delayed{gate: make(chan struct{}), done: make(chan struct{})}
	r := disk.NewTimeoutReader(d, time.Millisecond)
	b := []byte{'B'}
	if _, err := r.ReadAt(b, 0); err == nil {
		t.Fatal("expected timeout")
	}
	b[0] = 'C'
	close(d.gate)
	<-d.done
	if b[0] != 'C' {
		t.Fatalf("After timeout caller reused buffer with 'C', late reader overwrote it to %q", b)
	}
}

func TestReviewBtrfs(t *testing.T) {
	w := NewSafeWriter(nil, t.TempDir())
	src := &btrfs.FSTreeFile{Extents: []btrfs.FSExtent{{IsInline: true, Length: 512, Compression: btrfs.BTRFS_COMPRESSION_LZO, InlineData: []byte("compressed data")}}}
	path := filepath.Join(t.TempDir(), "a.txt")
	file := &types.RecoveredFile{Size: 512}
	err := w.WriteBtrfsFile(file, src, &btrfs.ExtendedSuperblock{}, nil, 0, path)
	got, _ := os.ReadFile(path)
	if err == nil {
		t.Fatalf("Btrfs LZO decode unsupported, err=nil, isAllZero=%v sha=%s", bytes.Equal(got, make([]byte, 512)), file.SHA256)
	}
}

func TestReviewTemp(t *testing.T) {
	w := NewSafeWriter(nil, t.TempDir())
	outDir := t.TempDir()
	for _, name := range []string{"report.txt.tmp", "report.txt"} {
		f := &types.RecoveredFile{ID: name, FileName: name, OriginalPath: name, Source: "ntfs", Size: int64(len(name))}
		out, err := w.GenerateOutputPath(f, outDir)
		if err != nil {
			t.Fatal(err)
		}
		err = w.WriteNTFSFile(f, &ntfs.MFTEntry{IsResident: true, ResidentData: []byte(name)}, &ntfs.BootSector{}, 0, out)
		if err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(outDir, "ntfs", "report.txt.tmp"))
	if err != nil || string(b) != "report.txt.tmp" {
		t.Fatalf("first restored file lost: %v contents=%q", err, b)
	}
}

func TestReviewAndroid(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("ANDROID BACKUP\n4\n0\nnone\n")
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "apps/com.example/files/note.txt", Mode: 0600, Size: 3, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test.ab")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	e := NewEngine()
	defer e.Shutdown()
	files, err := e.ScanAndroidBackup(context.Background(), path, "", nil, nil)
	if err != nil || len(files) != 1 {
		t.Fatalf("scan err=%v files=%v", err, files)
	}
	out := t.TempDir()
	if err := e.ValidateRecoveryTarget(out); err != nil {
		t.Fatal(err)
	}
	r, err := e.Recover([]string{files[0].ID}, out, RecoverCallbacks{})
	if err != nil || r.Succeeded != 1 {
		t.Fatalf("scan files=%d, Engine.Results=%d, preflight OK, recovery err=%v", len(files), len(e.Results().Files), err)
	}
}

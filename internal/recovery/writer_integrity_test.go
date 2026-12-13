package recovery

import (
	"bytes"
	"compress/zlib"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"data-recovery/internal/btrfs"
	"data-recovery/internal/types"
)

func TestPublishRejectsConflictsAndCleansIncompleteFiles(t *testing.T) {
	dir := t.TempDir()
	writer := NewSafeWriter(nil, dir)
	path := filepath.Join(dir, "existing")
	requireSourceOK(t, os.WriteFile(path, []byte("original"), 0600))
	for _, n := range []int64{3, 10} {
		f := &types.RecoveredFile{Source: "ntfs", Size: n}
		err := writer.writeBytes(f, path, []byte("new"), n)
		if err == nil || f.SHA256 != "" {
			t.Fatalf("expected unpublished output, err=%v SHA=%q", err, f.SHA256)
		}
		if n == 3 && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		requireSourceOK(t, err)
		if string(got) != "original" {
			t.Fatalf("overwrote existing output: %q", got)
		}
	}
	files, err := os.ReadDir(dir)
	requireSourceOK(t, err)
	if len(files) != 1 {
		t.Fatalf("leaked temp files: %v", files)
	}
}

func TestRecoveryConfinesOutputAndReplacesManifestLink(t *testing.T) {
	src, out, outside := t.TempDir(), t.TempDir(), t.TempDir()
	requireSourceOK(t, os.WriteFile(filepath.Join(src, "note.txt"), []byte("data"), 0600))
	if err := os.Symlink(outside, filepath.Join(out, "adb-pull")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	victim := filepath.Join(outside, "note")
	requireSourceOK(t, os.WriteFile(victim, []byte("original"), 0600))
	requireSourceOK(t, os.Symlink(victim, filepath.Join(out, "manifest.json")))
	e := NewEngine()
	defer e.Shutdown()
	requireSourceOK(t, e.ScanLocalDirectory(t.Context(), src, "adb-pull", nil))
	id := e.Results().Files[0].ID
	r, err := e.Recover([]string{id, "missing", id}, out, RecoverCallbacks{})
	requireSourceOK(t, err)
	if r.Total != 2 || r.Failed != 2 || r.Records[1].FileID != "missing" {
		t.Fatalf("result=%+v", r)
	}
	files, err := os.ReadDir(outside)
	requireSourceOK(t, err)
	if len(files) != 1 {
		t.Fatalf("unexpected files outside output root: %v", files)
	}
	got, err := os.ReadFile(victim)
	requireSourceOK(t, err)
	if string(got) != "original" {
		t.Fatalf("manifest overwrote symlink target: %q", got)
	}
}

func TestTruncatedBtrfsStreamMustNotPublish(t *testing.T) {
	var buf bytes.Buffer
	z := zlib.NewWriter(&buf)
	_, err := z.Write([]byte("plain"))
	requireSourceOK(t, err)
	requireSourceOK(t, z.Close())
	// The decoder can return the entire uncompressed content before reporting
	// an invalid or truncated checksum. The output is still unverified.
	ext := btrfs.FSExtent{IsInline: true, Length: 5, Compression: btrfs.BTRFS_COMPRESSION_ZLIB, InlineData: buf.Bytes()[:buf.Len()-2]}
	src := &btrfs.FSTreeFile{Extents: []btrfs.FSExtent{ext}}
	dir := t.TempDir()
	path := filepath.Join(dir, "output")
	f := &types.RecoveredFile{Size: 5, Source: "btrfs"}
	w := NewSafeWriter(nil, dir)
	if err := w.WriteBtrfsFile(f, src, &btrfs.ExtendedSuperblock{}, nil, 0, path); err == nil {
		t.Fatal("truncated zlib checksum accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected output: %v", err)
	}
}

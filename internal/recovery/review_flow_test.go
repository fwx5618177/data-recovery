package recovery

import (
	"archive/zip"
	"bytes"
	"data-recovery/internal/disk"
	"data-recovery/internal/raid"
	"data-recovery/internal/session"
	"data-recovery/internal/testutil"
	"data-recovery/internal/types"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func checkReview(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func reviewImage(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "input.img")
	checkReview(t, os.WriteFile(p, data, 0600))
	return p
}

func reviewVerifyExport(t *testing.T, e *Engine, f *types.RecoveredFile, want []byte) {
	t.Helper()
	r, err := e.Recover([]string{f.ID}, t.TempDir(), RecoverCallbacks{})
	checkReview(t, err)
	if len(r.Records) != 1 || r.Succeeded != 1 {
		t.Fatalf("unexpected result %+v", r)
	}
	got, err := os.ReadFile(r.Records[0].OutputPath)
	checkReview(t, err)
	if !bytes.Equal(got, want) {
		t.Errorf("file=%s state=%s expected=%d bytes actual=%d bytes all_zero=%v confidence=%.3f", f.FileName, r.Records[0].State, len(want), len(got), bytes.Equal(got, make([]byte, len(got))), f.Confidence)
	}
}

// Minimal synthetic layout consumed by the project's HFS+ detector and catalog parser.
// Fully exercised through Scan and Recover, with no mutation of Engine internals.
func TestReviewHFSScanAndExport(t *testing.T) {
	const block = 4096
	img := make([]byte, 4<<20)
	h := img[1024:]
	be := binary.BigEndian
	be.PutUint16(h, 0x482b)
	be.PutUint16(h[2:], 4)
	be.PutUint32(h[40:], block)
	be.PutUint32(h[44:], uint32(len(img)/block))
	be.PutUint64(h[0xe8:], block)
	be.PutUint32(h[0xe8+12:], 1)
	be.PutUint32(h[0xe8+16:], 2)
	be.PutUint32(h[0xe8+20:], 1)
	n := img[block*2 : block*3]
	n[8], n[9] = 255, 1
	be.PutUint16(n[10:], 1)
	k := n[14:]
	name := "audit.txt"
	keyLen := 8 + len(name)*2
	be.PutUint16(k, uint16(keyLen-2))
	be.PutUint32(k[2:], 2)
	be.PutUint16(k[6:], uint16(len(name)))
	for i, r := range name {
		be.PutUint16(k[8+2*i:], uint16(r))
	}
	v := k[keyLen:]
	be.PutUint16(v, 2)
	be.PutUint32(v[8:], 200)
	want := bytes.Repeat([]byte{'A'}, 512)
	be.PutUint64(v[0x58:], uint64(len(want)))
	be.PutUint32(v[0x58+12:], 1)
	be.PutUint32(v[0x58+16:], 10)
	be.PutUint32(v[0x58+20:], 1)
	be.PutUint16(n[block-2:], 14)
	be.PutUint16(n[block-4:], uint16(14+keyLen+0xf8))
	copy(img[10*block:], want)
	e := NewEngine()
	defer e.Shutdown()
	s, err := e.Scan(reviewImage(t, img), types.ScanFull, ScanCallbacks{})
	checkReview(t, err)
	for _, f := range s.Files {
		if f.Source == "hfsplus" && f.FileName == name {
			reviewVerifyExport(t, e, f, want)
			return
		}
	}
	t.Fatalf("catalog fixture not detected: %d files", len(s.Files))
}

func reviewZip(t *testing.T) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	entry, err := w.Create("a.txt")
	checkReview(t, err)
	_, err = entry.Write([]byte("original content!"))
	checkReview(t, err)
	checkReview(t, w.Close())
	return b.Bytes()
}

func TestReviewZipNeighbors(t *testing.T) {
	want := reviewZip(t)
	img := make([]byte, 4<<20)
	copy(img, want)
	copy(img[4096:], want)
	e := NewEngine()
	defer e.Shutdown()
	s, err := e.Scan(reviewImage(t, img), types.ScanDeep, ScanCallbacks{})
	checkReview(t, err)
	for _, f := range s.Files {
		if f.Extension == "zip" && f.Offset == 0 {
			reviewVerifyExport(t, e, f, want)
			return
		}
	}
	t.Fatalf("zip fixture not detected: %d files", len(s.Files))
}

func TestReviewRAIDExport(t *testing.T) {
	want := reviewZip(t)
	img := make([]byte, 4<<20)
	copy(img, want)
	r, err := raid.NewReader(raid.Config{Level: raid.Level1, Disks: []disk.DiskReader{testutil.NewMemReader(img), testutil.NewMemReader(img)}})
	checkReview(t, err)
	checkReview(t, r.Open())
	e := NewEngine()
	defer e.Shutdown()
	s, err := e.ScanWithReader(r, types.ScanDeep, ScanCallbacks{})
	checkReview(t, err)
	checkReview(t, r.Close())
	for _, f := range s.Files {
		if f.Extension == "zip" && f.Offset == 0 {
			t.Logf("scan found %s, device=%s", f.ID, r.DevicePath())
			reviewVerifyExport(t, e, f, want)
			return
		}
	}
	t.Fatalf("RAID fixture not detected: %d files", len(s.Files))
}

func TestReviewSessionKeepsFiles(t *testing.T) {
	s, err := session.NewStoreInDir(t.TempDir())
	checkReview(t, err)
	meta := session.Snapshot{DrivePath: "demo.img", Mode: "deep"}
	checkReview(t, s.Save(meta))
	checkReview(t, s.AppendFiles([]*types.RecoveredFile{{ID: "1"}, {ID: "2"}}))
	checkReview(t, s.Compact())
	before, err := s.Load()
	checkReview(t, err)
	if before == nil || len(before.Files) != 2 {
		t.Fatal("invalid baseline")
	}
	meta.Progress.Percent = 42
	checkReview(t, s.Save(meta))
	after, err := s.Load()
	checkReview(t, err)
	if after == nil {
		t.Fatal("missing snapshot")
	}
	if len(after.Files) != 2 {
		t.Fatalf("after compact: %d files, after metadata save: %d files", len(before.Files), len(after.Files))
	}
}

type reviewUnreadable struct{ disk.DiskReader }

func (r reviewUnreadable) ReadAt(p []byte, off int64) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestReviewZeroReadableBytes(t *testing.T) {
	e := NewEngine()
	defer e.Shutdown()
	var progress types.ScanProgress
	res, err := e.ScanWithReader(reviewUnreadable{testutil.NewMemReader(make([]byte, 8192))}, types.ScanDeep, ScanCallbacks{OnProgress: func(p types.ScanProgress) { progress = p }})
	if err == nil {
		t.Fatalf("read 0 bytes, reported total=%d percent=%.1f and nil error", res.TotalScanned, progress.Percent)
	}
}

// Control case. A single archive should round-trip identically.
func TestReviewControlSingleZip(t *testing.T) {
	want := reviewZip(t)
	img := make([]byte, 4<<20)
	copy(img, want)
	e := NewEngine()
	defer e.Shutdown()
	s, err := e.Scan(reviewImage(t, img), types.ScanDeep, ScanCallbacks{})
	checkReview(t, err)
	for _, f := range s.Files {
		if f.Extension == "zip" && f.Offset == 0 {
			reviewVerifyExport(t, e, f, want)
			return
		}
	}
	t.Fatal("single archive not found")
}

// Compare bytes returned through DiskReader, including metadata probes, not physical disk I/O.
type reviewMeteredReader struct {
	disk.DiskReader
	bytes atomic.Int64
}

func (r *reviewMeteredReader) ReadAt(buf []byte, offset int64) (int, error) {
	n, err := r.DiskReader.ReadAt(buf, offset)
	r.bytes.Add(int64(n))
	return n, err
}
func TestReviewReadVolume(t *testing.T) {
	for _, count := range []int{1, 10} {
		var data bytes.Buffer
		w := zip.NewWriter(&data)
		for i := 0; i < count; i++ {
			file, err := w.Create(fmt.Sprintf("f-%02d.txt", i))
			checkReview(t, err)
			_, err = file.Write([]byte("example"))
			checkReview(t, err)
		}
		checkReview(t, w.Close())
		img := make([]byte, 4<<20)
		copy(img, data.Bytes())
		reader := &reviewMeteredReader{DiskReader: testutil.NewMemReader(img)}
		e := NewEngine()
		result, err := e.ScanWithReader(reader, types.ScanDeep, ScanCallbacks{})
		checkReview(t, err)
		t.Logf("entries=%d zip=%d bytes image=%d bytes reader=%d bytes multiple=%.2fx results=%d", count, data.Len(), len(img), reader.bytes.Load(), float64(reader.bytes.Load())/float64(len(img)), len(result.Files))
		e.Shutdown()
		if got := reader.bytes.Load(); got > 2*int64(len(img)) {
			t.Errorf("%d ZIP entries: read %d bytes for a %d byte image, limit 2x", count, got, len(img))
		}
		if len(result.Files) != 1 {
			t.Fatalf("%d ZIP entries: got %d files, want one archive", count, len(result.Files))
		}
		if f := result.Files[0]; f.Extension != "zip" || f.Offset != 0 || f.Size != int64(data.Len()) || !f.IsValid {
			t.Errorf("%d ZIP entries: invalid archive result %+v", count, f)
		}
	}
}

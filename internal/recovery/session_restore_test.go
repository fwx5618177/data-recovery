package recovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"testing"

	"data-recovery/internal/disk"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
)

func TestResumeKeepsDurableFilesOnceAndRescansSuffix(t *testing.T) {
	archive := reviewZip(t)
	image := make([]byte, 4<<20)
	copy(image, archive)
	copy(image[4096:], archive)
	path := reviewImage(t, image)
	e := NewEngine()
	fp, err := SourceFingerprint(path)
	checkReview(t, err)
	scan, err := e.Scan(path, types.ScanDeep, ScanCallbacks{})
	checkReview(t, err)
	e.Shutdown()
	if len(scan.Files) < 2 {
		t.Fatalf("wanted two archives, got %d", len(scan.Files))
	}
	snap := &session.Snapshot{DrivePath: path, SourceFingerprint: fp, Files: scan.Files, CarverResumeOffset: 4096, Mode: "deep"}
	snap.Files = append(snap.Files, snap.Files...)
	// The first boundary cuts the archive before its end marker. The last
	// boundary simulates a stop during validation, after all reads finished.
	for _, off := range []int64{64, 4096, int64(len(image))} {
		snap.CarverResumeOffset = off
		seen := make(map[string]int)
		var last types.ScanProgress
		cb, err := PrepareResume(snap, ScanCallbacks{
			OnFileFound: func(f *types.RecoveredFile) { seen[f.ID]++ },
			OnProgress: func(p types.ScanProgress) {
				if p.Phase == "carving" {
					last = p
				}
			},
		})
		checkReview(t, err)
		next := NewEngine()
		t.Cleanup(next.Shutdown)
		res, err := next.Scan(path, types.ScanDeep, cb)
		checkReview(t, err)
		if last.BytesScanned != int64(len(image)) || last.TotalBytes != int64(len(image)) || last.FilesFound != len(scan.Files) {
			t.Fatalf("resume reported suffix only: %+v", last)
		}
		if next.carverStartOffset != off || len(res.Files) != len(scan.Files) || seen["carve_0"] != 1 || seen["carve_4096"] != 1 {
			t.Fatalf("resumed offset=%d got=%v", next.carverStartOffset, seen)
		}
		for _, f := range res.Files {
			if f.Extension == "zip" {
				reviewVerifyExport(t, next, f, archive)
			}
		}
	}
}

func fragmentedFATImage() ([]byte, []byte) {
	// FAT16. The file spans non-contiguous clusters 2 and 4. Reopening
	// only the raw offset would read zeroes from cluster 3.
	const sector = 512
	img := make([]byte, 10000*sector)
	le := binary.LittleEndian
	le.PutUint16(img[11:], sector)
	img[13], img[16] = 1, 2
	le.PutUint16(img[14:], 1)
	le.PutUint16(img[17:], 512)
	le.PutUint16(img[19:], 10000)
	le.PutUint16(img[22:], 40)
	le.PutUint16(img[510:], 0xaa55)
	for _, fat := range []int{1, 41} {
		le.PutUint16(img[fat*sector+4:], 4)
		le.PutUint16(img[fat*sector+8:], 0xffff)
	}
	root := img[81*sector:]
	copy(root, "SAMPLE  TXT")
	root[11] = 0x20
	le.PutUint16(root[26:], 2)
	le.PutUint32(root[28:], 2*sector)
	want := append(bytes.Repeat([]byte("a"), sector), bytes.Repeat([]byte("b"), sector)...)
	copy(img[113*sector:], want[:sector])
	copy(img[115*sector:], want[sector:])
	return img, want
}

func TestRestoreRebuildsFATSource(t *testing.T) {
	img, want := fragmentedFATImage()
	path := reviewImage(t, img)
	e := NewEngine()
	snap := &session.Snapshot{DrivePath: path, Mode: "full"}
	result, err := e.Scan(path, types.ScanFull, ScanCallbacks{OnSourceFingerprint: func(fp string, err error) error { snap.SourceFingerprint = fp; return err }})
	checkReview(t, err)
	e.Shutdown()
	for _, f := range result.Files {
		if f.Source == "fat" {
			snap.Files = append(snap.Files, f)
		}
	}
	if len(snap.Files) != 1 {
		t.Fatalf("invalid FAT fixture %+v", snap.Files)
	}
	next := NewEngine()
	defer next.Shutdown()
	checkReview(t, next.RestoreScan(snap))
	preview, err := next.ReadFilePreview(snap.Files[0].ID, len(want))
	checkReview(t, err)
	if !bytes.Equal(preview, want) {
		t.Fatal("preview missed non-contiguous cluster")
	}
	reviewVerifyExport(t, next, snap.Files[0], want)
}

func TestRestoreAndResumeRejectSourceChangesWithoutClearingLiveResults(t *testing.T) {
	img := make([]byte, 4<<20)
	copy(img, reviewZip(t))
	path := reviewImage(t, img)
	e := NewEngine()
	defer e.Shutdown()
	fp, err := SourceFingerprint(path)
	checkReview(t, err)
	scan, err := e.Scan(path, types.ScanDeep, ScanCallbacks{})
	checkReview(t, err)
	snap := &session.Snapshot{DrivePath: path, Mode: "deep", Files: scan.Files, SourceFingerprint: fp}
	checkReview(t, e.RestoreScan(snap))
	cb, err := PrepareResume(snap, ScanCallbacks{})
	checkReview(t, err)
	img[0]++
	checkReview(t, os.WriteFile(path, img, 0600))
	if err := e.RestoreScan(snap); err == nil {
		t.Fatal("accepted replaced image")
	}
	if _, err := PrepareResume(snap, ScanCallbacks{}); err == nil {
		t.Fatal("accepted changed source on resume")
	}
	if _, err := e.Scan(path, types.ScanDeep, cb); err == nil {
		t.Fatal("ignored source change after preflight")
	}
	if _, err := e.ReadFilePreview(scan.Files[0].ID, 32); err == nil {
		t.Fatal("preview accepted replaced image")
	}
	if len(e.Results().Files) != len(scan.Files) {
		t.Fatal("unsuccessful restore destroyed live results")
	}
	snap.SourceFingerprint = ""
	if err := e.RestoreScan(snap); err == nil {
		t.Fatal("accepted unverifiable legacy snapshot")
	}
}

func TestCancellationDuringValidationKeepsFinalCarvingBoundary(t *testing.T) {
	img := make([]byte, 4<<20)
	copy(img, reviewZip(t))
	e := NewEngine()
	defer e.Shutdown()
	var completed bool
	res, err := e.Scan(reviewImage(t, img), types.ScanDeep, ScanCallbacks{OnProgress: func(p types.ScanProgress) {
		if p.Phase == "validating" {
			cancel, _, _ := e.snapshotScanState()
			cancel()
		}
		if p.Phase == "complete" {
			completed = true
		}
	}})
	if !errors.Is(err, context.Canceled) || res != nil || completed || e.CurrentCarverOffset() != int64(len(img)) {
		t.Fatalf("result=%v err=%v completed=%v boundary=%d", res, err, completed, e.CurrentCarverOffset())
	}
}

func TestLiveScanRejectsReplacedImageBeforePreviewOrRecovery(t *testing.T) {
	for _, withCallback := range []bool{false, true} {
		img := make([]byte, 4<<20)
		copy(img, reviewZip(t))
		path := reviewImage(t, img)
		e := NewEngine()
		t.Cleanup(e.Shutdown)
		var cb ScanCallbacks
		calls := 0
		if withCallback {
			cb.OnSourceFingerprint = func(_ string, err error) error { calls++; return err }
		}
		result, err := e.Scan(path, types.ScanDeep, cb)
		checkReview(t, err)
		if len(result.Files) == 0 || withCallback && calls != 1 {
			t.Fatal("scan did not identify the fixture exactly once")
		}
		id := result.Files[0].ID
		_, err = e.ReadFilePreview(id, 32)
		checkReview(t, err)
		before, err := os.Stat(path)
		checkReview(t, err)
		img[0]++
		checkReview(t, os.WriteFile(path, img, 0600))
		checkReview(t, os.Chtimes(path, before.ModTime(), before.ModTime()))
		if _, err := e.ReadFilePreview(id, 32); err == nil {
			t.Fatal("live preview used replacement image")
		}
		out := t.TempDir()
		if _, err := e.Recover([]string{id}, out, RecoverCallbacks{}); err == nil {
			t.Fatal("live recovery used replacement image")
		}
		written, err := os.ReadDir(out)
		checkReview(t, err)
		if len(written) != 0 {
			t.Fatalf("wrote files before source verification: %v", written)
		}
	}
}

func TestWrappedScanDetectsReplacedFileWithUnchangedSamples(t *testing.T) {
	img := make([]byte, 4<<20)
	copy(img, reviewZip(t))
	path := reviewImage(t, img)
	e := NewEngine()
	defer e.Shutdown()
	r := disk.NewReader(path)
	checkReview(t, r.Open())
	wrapped := disk.NewResilientReader(disk.NewTimeoutReader(r, 0), 512, 0)
	res, err := e.ScanWithReader(wrapped, types.ScanDeep, ScanCallbacks{})
	checkReview(t, err)
	checkReview(t, r.Close())
	if len(res.Files) == 0 {
		t.Fatal("missing test file")
	}
	before, err := os.Stat(path)
	checkReview(t, err)
	checkReview(t, os.Rename(path, path+".old"))
	img[1<<20]++ // outside the start, middle and end samples
	checkReview(t, os.WriteFile(path, img, 0600))
	checkReview(t, os.Chtimes(path, before.ModTime(), before.ModTime()))
	if _, err := e.ReadFilePreview(res.Files[0].ID, 32); err == nil {
		t.Fatal("accepted another file with the same sampled bytes and mtime")
	}
}

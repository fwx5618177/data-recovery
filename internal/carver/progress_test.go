package carver

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"testing"

	"data-recovery/internal/disk"
	"data-recovery/internal/signature"
	"data-recovery/internal/testutil"
	"data-recovery/internal/types"
)

type scanReader struct {
	disk.DiskReader
	read func([]byte, int64) (int, error)
}

func (r scanReader) ReadAt(b []byte, off int64) (int, error) { return r.read(b, off) }

func scanEngine(r disk.DiskReader) *Engine {
	cfg := DefaultConfig()
	cfg.ChunkSize = 512
	cfg.Workers = 2
	return NewEngine(r, signature.NewSignatureDB(), cfg)
}

func TestScanNoReadableData(t *testing.T) {
	raw := scanReader{testutil.NewMemReader(make([]byte, 1537)), func([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }}
	for name, reader := range map[string]disk.DiskReader{"raw": raw, "resilient": disk.NewResilientReader(raw, 512, 1)} {
		t.Run(name, func(t *testing.T) {
			e := scanEngine(reader)
			var p types.ScanProgress
			err := e.Scan(t.Context(), 0, 1537, func(progress types.ScanProgress) { p = progress }, nil)
			if !errors.Is(err, ErrNoReadableData) || p.Percent == 100 || p.BytesScanned != 0 || e.BytesScanned() != 0 || p.SkippedBytes+p.ZeroFilledBytes != 1537 || e.CommittedBytes() != 0 {
				t.Fatalf("scan error=%v, progress=%+v", err, p)
			}
		})
	}
}

func TestScanPartialReadsExcludeOverlap(t *testing.T) {
	base := testutil.NewMemReader(make([]byte, 1537))
	r := scanReader{base, func(b []byte, off int64) (int, error) {
		switch off {
		case 0:
			return 512, io.ErrUnexpectedEOF // only overlap failed
		case 512:
			return 50, io.ErrUnexpectedEOF
		}
		return base.ReadAt(b, off)
	}}
	e := scanEngine(r)
	var p types.ScanProgress
	if err := e.Scan(t.Context(), 0, 1537, func(progress types.ScanProgress) { p = progress }, nil); err != nil {
		t.Fatal(err)
	}
	skipped, filled, gaps := e.ReadFailures()
	if skipped != 462 || filled != 0 || len(gaps) != 1 || gaps[0].Offset != 562 || gaps[0].Size != 462 || p.BytesScanned != 1075 || p.SkippedBytes != skipped || e.CommittedBytes() != 512 {
		t.Fatalf("progress=%+v skipped=%d filled=%d gaps=%+v committed=%d", p, skipped, filled, gaps, e.CommittedBytes())
	}
}

func TestScanClosedReaderStops(t *testing.T) {
	base := testutil.NewMemReader(make([]byte, 1537))
	var calls atomic.Int32
	raw := scanReader{base, func([]byte, int64) (int, error) { calls.Add(1); return 0, fmt.Errorf("file: %w", os.ErrClosed) }}
	rr := disk.NewResilientReader(raw, 512, 2)
	err := scanEngine(rr).Scan(t.Context(), 0, 1537, nil, nil)
	if !errors.Is(err, os.ErrClosed) || calls.Load() != 1 || len(rr.BadSectors()) != 0 {
		t.Fatalf("err=%v calls=%d bad=%v", err, calls.Load(), rr.BadSectors())
	}
}

func TestScanCheckpointWaitsForCallback(t *testing.T) {
	data := make([]byte, 4*512)
	copy(data[111:], buildMinimalPNG())
	e := scanEngine(testutil.NewMemReader(data))
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- e.Scan(t.Context(), 100, int64(len(data)), nil, func(*types.RecoveredFile) { close(entered); <-release })
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("scan returned before callback: %v", err)
	}
	if got := e.CommittedBytes(); got != 0 {
		t.Errorf("committed %d bytes while first callback is blocked", got)
	}
	e.Stop()
	close(release)
	if err := <-done; !errors.Is(err, context.Canceled) || e.CommittedBytes() != 0 {
		t.Fatalf("stopped scan err=%v committed=%d", err, e.CommittedBytes())
	}
}

func TestScanZIPUsesSinglePass(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := range 40 {
		if _, err := w.Create(fmt.Sprintf("member-%d.txt", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// EOCD straddles a chunk boundary. A second archive follows immediately.
	start := 8192 - (buf.Len() - 22) - 2
	img := make([]byte, 1<<20)
	copy(img[start:], buf.Bytes())
	copy(img[start+buf.Len():], buf.Bytes())
	base := testutil.NewMemReader(img)
	var read atomic.Int64
	r := scanReader{base, func(b []byte, off int64) (int, error) {
		n, err := base.ReadAt(b, off)
		read.Add(int64(n))
		return n, err
	}}
	e := scanEngine(r)
	found := map[int64]int64{}
	err := e.Scan(t.Context(), 0, int64(len(img)), nil, func(f *types.RecoveredFile) {
		if f.Extension == "zip" {
			found[f.Offset] = f.Size
		}
	})
	if err != nil || len(found) != 2 || found[int64(start)] != int64(buf.Len()) || found[int64(start+buf.Len())] != int64(buf.Len()) || read.Load() > int64(len(img))*2 {
		t.Fatalf("err=%v found=%v read=%d", err, found, read.Load())
	}
}

func TestScanCheckpointExcludesZeroFilledRanges(t *testing.T) {
	base := testutil.NewMemReader(make([]byte, 3072))
	r := scanReader{base, func(p []byte, off int64) (int, error) {
		if off < 1536 && off+int64(len(p)) > 1024 {
			return 0, io.ErrUnexpectedEOF
		}
		return base.ReadAt(p, off)
	}}
	e := scanEngine(disk.NewResilientReader(r, 512, 1))
	if err := e.Scan(t.Context(), 512, 3072, nil, nil); err != nil {
		t.Fatal(err)
	}
	skipped, filled, gaps := e.ReadFailures()
	if skipped != 0 || filled != 512 || len(gaps) != 1 || gaps[0].Offset != 1024 || e.CommittedBytes() != 512 || e.BytesScanned() != 2048 {
		t.Fatalf("skipped=%d filled=%d gaps=%v committed=%d read=%d", skipped, filled, gaps, e.CommittedBytes(), e.BytesScanned())
	}
}

func TestCarverRecoverFilePreservesExistingOutputAndRejectsGaps(t *testing.T) {
	img := make([]byte, 512)
	base := testutil.NewMemReader(img)
	e := scanEngine(base)
	f := &types.RecoveredFile{Offset: 0, Size: int64(len(img))}
	path := t.TempDir() + "/target"
	if err := e.RecoverFile(f, base, path); err != nil {
		t.Fatal(err)
	}
	if err := e.RecoverFile(f, base, path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing file was not protected: %v", err)
	}
	failed := scanReader{base, func([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }}
	if err := e.RecoverFile(f, disk.NewResilientReader(failed, 512, 1), path+".bad"); err == nil {
		t.Fatal("export silently substituted zeros")
	}
	if _, err := os.Stat(path + ".bad"); !os.IsNotExist(err) {
		t.Fatalf("corrupt output left behind: %v", err)
	}
}

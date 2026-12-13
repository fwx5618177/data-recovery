package disk

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type closingTestReader struct {
	*flakyReader
	calls atomic.Int32
}

func (r *closingTestReader) ReadAt([]byte, int64) (int, error) {
	if r.calls.Add(1) == 1 {
		return 0, io.ErrUnexpectedEOF
	}
	return 0, os.ErrClosed
}

func TestReaderClosedDuringFallback(t *testing.T) {
	r := &closingTestReader{flakyReader: &flakyReader{data: make([]byte, 4096)}}
	rr := NewResilientReader(r, 512, 3)
	if n, err := rr.ReadAt(make([]byte, 1024), 0); n != 0 || !errors.Is(err, os.ErrClosed) || len(rr.BadSectors()) != 0 || r.calls.Load() != 2 {
		t.Fatalf("n=%d err=%v bad=%v calls=%d", n, err, rr.BadSectors(), r.calls.Load())
	}
	r.calls.Store(0)
	var last ImageProgress
	n, err := DumpDiskToImage(t.Context(), r, filepath.Join(t.TempDir(), "output.img"), DefaultImageOptions(), func(p ImageProgress) { last = p })
	if n != 0 || !errors.Is(err, os.ErrClosed) || last.BytesBad != 0 || r.calls.Load() != 2 {
		t.Fatalf("image bytes=%d err=%v progress=%v calls=%d", n, err, last, r.calls.Load())
	}
}

type stalledTestReader struct {
	DiskReader
	release chan struct{}
}

func (r stalledTestReader) ReadAt(b []byte, _ int64) (int, error) {
	<-r.release
	return len(b), nil
}

func TestTimeoutReaderBoundsPendingRequests(t *testing.T) {
	raw := stalledTestReader{release: make(chan struct{})}
	defer close(raw.release)
	r := NewTimeoutReader(raw, 2*time.Millisecond)
	for range maxPendingReads {
		if _, err := r.ReadAt(make([]byte, 1), 0); !errors.Is(err, errTimeoutIO) {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if _, err := r.ReadAt(make([]byte, 1), 0); !errors.Is(err, errReadQueueStalled) || !IsReaderUnavailable(err) {
		t.Fatalf("queue full: %v", err)
	}
	if err := r.Cancel(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadAt(make([]byte, 1), 0); !errors.Is(err, ErrReaderCancelled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestPoisonCacheIsBounded(t *testing.T) {
	r := NewResilientReader(nil, 512, 1)
	r.markPoisoned(0, (maxPoisonedSectors+2)*512)
	if n := len(r.poisonCache); n > maxPoisonedSectors || !r.isPoisoned((maxPoisonedSectors+1)*512) {
		t.Fatalf("poison cache size %d, latest sector must remain cached", n)
	}
}

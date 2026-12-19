package surface

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/testutil"
)

func options() Options { return Options{BlockBytes: 4096, Timeout: time.Second, MaxErrors: 3} }

func TestScanImage(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 4096*97+17)
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int64{0, 1, 4097, 1 << 30} {
		opt := options()
		opt.LimitBytes = limit
		r := Scan(t.Context(), "<script>bad()</script>", path, opt, Hooks{})
		full := limit == 0 || limit >= int64(len(data))
		if r.FullRead() != full || r.Read != r.Planned || r.IsDevice || r.Before != nil || len(r.Segments) > 48 || r.Errors != 0 || (!full && r.Status != "partial") {
			t.Fatalf("%+v", r)
		}
		var out bytes.Buffer
		if err := r.HTML(&out); err != nil || strings.Contains(out.String(), "<script>") || !strings.Contains(out.String(), "镜像") {
			t.Fatal(err, out.String())
		}
		r.Segments[0].Offset = 9
		if r.Validate() == nil {
			t.Fatal("accepted invalid segment")
		}
		r.Segments[0].Offset = 0
		r.Options.LimitBytes = 99
		if r.Validate() == nil {
			t.Fatal("accepted invalid planned range")
		}
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, actual) {
		t.Fatal("input changed", err)
	}
}

func TestLatencyBuckets(t *testing.T) {
	for ms, want := range map[int]int{0: 0, 24: 0, 25: 1, 99: 1, 100: 2, 249: 2, 250: 3, 999: 3, 1000: 4} {
		if bin(time.Duration(ms)*time.Millisecond) != want {
			t.Fatal(ms)
		}
	}
}

type faultReader struct {
	disk.DiskReader
	read func([]byte, int64) (int, error)
}

func (f faultReader) ReadAt(b []byte, off int64) (int, error) { return f.read(b, off) }

func mock(read func([]byte, int64) (int, error)) faultReader {
	return faultReader{testutil.NewMemReader(make([]byte, 16384)), read}
}

func TestShortReadsAreNotGoodBlocks(t *testing.T) {
	r := Result{Planned: 3*4096 + 3, Options: options()}
	d := mock(func(b []byte, off int64) (int, error) {
		switch off {
		case 0:
			return 7, nil
		case 4096:
			return 0, io.ErrClosedPipe
		default:
			t.Errorf("read after unavailable")
			return 0, nil
		}
	})
	var log []Anomaly
	err := r.measure(t.Context(), d, Hooks{Anomaly: func(a Anomaly) error { log = append(log, a); return nil }})
	if !errors.Is(err, io.ErrClosedPipe) || r.Errors != 2 || r.Read != 7 || r.Attempted != 8192 || len(log) != 2 || log[1].Offset != 4096 || r.Bins != [5]int64{} {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestErrorBudget(t *testing.T) {
	r := Result{Planned: 4 * 4096, Options: options()}
	err := r.measure(t.Context(), mock(func([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }), Hooks{})
	if !errors.Is(err, io.ErrUnexpectedEOF) || r.Attempted != 3*4096 || r.Read != 0 || r.Errors != 3 {
		t.Fatal(r, err)
	}
}

func TestTimeoutStopsAtFirstBlockedRead(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	r := Result{Planned: 2 * 4096, Options: options()}
	r.Options.Timeout = 15 * time.Millisecond
	err := r.measure(t.Context(), mock(func(b []byte, _ int64) (int, error) { <-release; b[0] = 1; return len(b), nil }), Hooks{})
	if !errors.Is(err, context.DeadlineExceeded) || r.Read != 0 || r.Errors != 1 || r.Blocks != 1 {
		t.Fatal(r, err)
	}
}

func TestCancellationBeforeDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var reads atomic.Int32
	r := Result{Planned: 8192, Options: options()}
	err := r.measure(ctx, mock(func([]byte, int64) (int, error) { reads.Add(1); return 0, nil }), Hooks{Progress: func(*Result) error { cancel(); return nil }})
	if !errors.Is(err, context.Canceled) || reads.Load() != 0 {
		t.Fatal(err, reads.Load())
	}
}

func TestSmartReport(t *testing.T) {
	h := &disk.SmartHealth{Available: true, Healthy: true, Serial: "SN-A", Attributes: []disk.SmartAttribute{{ID: 197, Current: 100, Worst: 99}}}
	r := Result{Schema: Schema, ID: "sample", Source: "/dev/disk9", IsDevice: true, Platform: "test", Size: 8192, Sector: 512, Planned: 8192, Attempted: 8192, Read: 8192, Options: options(), Started: time.Now(), Finished: time.Now(), Before: h, After: h, Status: "complete", Blocks: 2, Bins: [5]int64{2}, Duration: 2 * time.Millisecond, Segments: []Segment{{0, 4096, time.Millisecond}, {4096, 4096, time.Millisecond}}}
	var out bytes.Buffer
	if err := r.HTML(&out); err != nil || !strings.Contains(out.String(), "待映射扇区") {
		t.Fatal(err)
	}
	r.Options.Serial = "OTHER"
	if err := r.Validate(); err == nil {
		t.Fatal("wrong serial accepted")
	}
}

func TestReadOnlyDevicePin(t *testing.T) {
	const id = "123456781234123412341234567890ab"
	r := &Result{IsDevice: true, Before: &disk.SmartHealth{}}
	if err := json.Unmarshal([]byte(`{"expectedDeviceId":"`+id+`"}`), &r.Options); err != nil {
		t.Fatal(err)
	}
	if err := r.checkHealth(&disk.SmartHealth{}); err == nil {
		t.Fatal("missing physical identity accepted")
	}
	if err := json.Unmarshal([]byte(`{"deviceId":"`+id+`"}`), r.Before); err != nil {
		t.Fatal(err)
	}
	if err := r.checkHealth(r.Before); err != nil {
		t.Fatal(err)
	}
	if err := r.prepare(nil); err != nil || r.Fingerprint != "win:"+id {
		t.Fatal(err, r.Fingerprint)
	}
	r.Options.RequireSmart = true
	if r.checkHealth(r.Before) == nil {
		t.Fatal("hardware ID used as SMART")
	}
}

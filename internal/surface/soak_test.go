package surface

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Exercise the real queue, counters, checkpoint and aggregation at multi-TiB
// offsets. The simulated reader leaves the reused zero buffer untouched. This
// checks the address space and bookkeeping, not drive performance or endurance.
func TestVirtualMultiTiB(t *testing.T) {
	if os.Getenv("DR_SURFACE_STRESS") != "1" {
		t.Skip("set DR_SURFACE_STRESS=1 to run the 4 TiB virtual scan")
	}
	const (
		size         int64 = 4<<40 + 17
		block        int64 = 1 << 20
		firstFault         = 2<<40 + block
		checkpointAt       = firstFault + 8*block
		secondFault        = 3<<40 + 4*block
		shortRead          = 513
		blocks             = size/block + 1
	)
	opt := Options{Mode: "full", BlockBytes: block, Timeout: 10 * time.Second, MaxErrors: 3, Passes: 1}
	r := &Result{Schema: Schema, Pass: 1, ID: "virtual-4TiB", Source: "synthetic.img", Fingerprint: "simulation", Options: opt, Size: size, Sector: 512, Planned: size, Status: "running", Started: time.Now()}
	var next, calls, recorded int64
	var tail Anomaly
	var faults []Anomaly
	read := func(b []byte, off int64) (int, error) {
		if off != next || off >= size || int64(len(b)) != min(block, size-off) {
			return 0, fmt.Errorf("unexpected request at %d, want %d, length %d: %w", off, next, len(b), io.ErrClosedPipe)
		}
		next += int64(len(b))
		calls++
		switch off {
		case firstFault:
			return 0, io.ErrUnexpectedEOF
		case secondFault:
			return shortRead, nil // must be recorded as a short read
		}
		return len(b), nil
	}
	hooks := Hooks{
		Block: func(a Anomaly) error {
			if a.Offset != recorded*block {
				return fmt.Errorf("record %d has offset %d", recorded, a.Offset)
			}
			recorded++
			if a.Offset == size-17 {
				tail = a
			}
			if a.Offset+a.Requested == checkpointAt {
				return context.Canceled
			}
			return nil
		},
		Anomaly: func(a Anomaly) error {
			if a.Error != "" {
				faults = append(faults, a)
			}
			return nil
		},
	}
	if err := r.measure(t.Context(), mock(read), hooks); !errors.Is(err, context.Canceled) || r.Attempted != checkpointAt || r.Errors != 1 {
		t.Fatalf("interruption: %v, attempted=%d, errors=%d", err, r.Attempted, r.Errors)
	}
	r.Status, r.Error, r.Finished = "cancelled", "simulated interruption", time.Now()
	dir := t.TempDir()
	lock, err := ClaimDirectory(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(dir, "progress.json")
	if err = SaveJSON(cp, r); err != nil {
		t.Fatal(err)
	}
	r, err = LoadCheckpoint(cp)
	if err != nil {
		t.Fatal(err)
	}
	r.Status, r.Error = "running", ""
	if err = r.measure(t.Context(), mock(read), hooks); err != nil {
		t.Fatal(err)
	}
	r.Status, r.Finished = "read_errors", time.Now()
	if err = r.Validate(); err != nil {
		t.Fatal(err)
	}
	if next != size || r.Attempted != size || calls != blocks || recorded != blocks || r.Blocks != blocks || tail.Requested != 17 || tail.ReadBytes != 17 || tail.Error != "" {
		t.Fatalf("unexpected final position %d, attempted=%d, calls=%d, records=%d, blocks=%d, tail=%+v", next, r.Attempted, calls, recorded, r.Blocks, tail)
	}
	if r.Read != size-2*block+shortRead || r.Errors != 2 || r.FullRead() || len(faults) != 2 || faults[0].Offset != firstFault || faults[0].ReadBytes != 0 || faults[1].Offset != secondFault || faults[1].ReadBytes != shortRead {
		t.Fatalf("read=%d errors=%d logged=%+v", r.Read, r.Errors, faults)
	}
	if len(r.Map) != 512 || len(r.Segments) != 48 {
		t.Fatalf("map=%d segments=%d", len(r.Map), len(r.Segments))
	}
	for _, v := range faults {
		if r.Map[v.Offset/block*512/blocks] != 5 {
			t.Fatalf("fault missing from map at %d", v.Offset)
		}
		found := false
		for _, a := range r.Alerts {
			if a == v {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("fault missing from alerts at %d", v.Offset)
		}
	}
	for i, v := range r.Map {
		if v < 0 {
			t.Fatalf("unmeasured cell %d", i)
		}
	}
	var accepted int64
	for _, n := range r.Bins {
		accepted += n
	}
	if accepted != blocks-r.Errors {
		t.Fatalf("successful blocks=%d", accepted)
	}
	t.Logf("virtual scan attempted=%d read=%d blocks=%d errors=%d offsets=[%d,%d] checkpoint=%d tail=%d", r.Attempted, r.Read, r.Blocks, r.Errors, firstFault, secondFault, checkpointAt, tail.ReadBytes)
}

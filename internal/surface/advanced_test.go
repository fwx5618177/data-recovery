package surface

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"data-recovery/internal/disk"
)

func fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "测试.img")
	if err := os.WriteFile(path, make([]byte, 4096*80+1), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRandomPermutation(t *testing.T) {
	for _, n := range []int64{1, 2, 3, 11, 1023, 1024, 1025, 50001} {
		seen := make(map[int64]bool)
		for i := range n {
			k := randomIndex(i, n)
			if k < 0 || k >= n || seen[k] {
				t.Fatal(n, i, k)
			}
			seen[k] = true
		}
	}
}

func TestPassesAndDeepRead(t *testing.T) {
	path := fixture(t)
	opt := options()
	opt.Mode = "random"
	opt.Passes = 3
	out := filepath.Join(t.TempDir(), "out")
	r, err := Run(t.Context(), "disk", path, out, opt, false, Hooks{})
	if err != nil || !r.FullRead() || r.Pass != 3 || len(r.History) != 2 || len(r.Map) != 81 || r.Grade.Level != "UNKNOWN" {
		t.Fatal(r, err)
	}
	if _, err := Load(filepath.Join(out, "pass-02.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(out, "result.json")); err != nil {
		t.Fatal(err)
	}
	opt.Mode = "deep"
	opt.BlockBytes = 128 << 10
	first := true
	d := mock(func(b []byte, off int64) (int, error) {
		if first {
			first = false
			return 0, io.ErrUnexpectedEOF
		}
		return len(b), nil
	})
	r = &Result{Options: opt, Planned: 128 << 10}
	err = r.measure(t.Context(), d, Hooks{})
	if err != nil || r.Errors != 1 || len(r.Retests) != 2 || r.Retests[1].Offset != 64<<10 || r.Read != 0 || r.Map[0] != 5 {
		t.Fatal(err, r)
	}
}

func TestResumeWithIdentityAndLocks(t *testing.T) {
	for _, mode := range []string{"full", "random"} {
		t.Run(mode, func(t *testing.T) {
			path := fixture(t)
			opt := options()
			opt.Mode = mode
			out := filepath.Join(t.TempDir(), "out")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var offsets []int64
			cp := filepath.Join(out, "progress.json")
			h := Hooks{Block: func(a Anomaly) error {
				offsets = append(offsets, a.Offset)
				if len(offsets) == 20 {
					if _, e := LoadCheckpoint(cp); e == nil {
						t.Fatal("accepted an active checkpoint")
					}
					cancel()
				}
				return nil
			}}
			r, err := Run(ctx, "one", path, out, opt, false, h)
			if err != nil || r.Status != "cancelled" || r.Blocks != 20 {
				t.Fatal(err, r)
			}
			if _, e := LoadCheckpoint(cp); e != nil {
				t.Fatal(e)
			}
			opt.ResumeFrom = cp
			resumed, err := Run(t.Context(), "two", path, out+"2", opt, false, h)
			if err != nil || !resumed.FullRead() || len(offsets) != 81 {
				t.Fatal(err, resumed, len(offsets))
			}
			clean := Scan(t.Context(), "clean", path, options(), Hooks{})
			if clean.Read != resumed.Read || clean.Blocks != resumed.Blocks {
				t.Fatal(clean, resumed)
			}
			seen := map[int64]bool{}
			for _, off := range offsets {
				if seen[off] {
					t.Fatal("duplicate read", off)
				}
				seen[off] = true
			}
			fi, _ := os.Stat(path)
			data := make([]byte, fi.Size())
			data[0] = 7
			if err = os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
			r, err = Run(t.Context(), "three", path, out+"3", opt, false, Hooks{})
			if err != nil || r.Status != "failed" || r.Read != 0 {
				t.Fatal("modified image accepted", err, r)
			}
		})
	}
}

func TestReplacedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "output")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	guard, err := WatchDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	if err = os.Rename(dir, dir+"old"); err != nil {
		t.Skip("renaming an open directory is blocked on this system")
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if guard.Check() == nil {
		t.Fatal("accepted replaced directory")
	}
}

func TestGrading(t *testing.T) {
	h := &disk.SmartHealth{Available: true, Healthy: true, Serial: "ABC", Attributes: []disk.SmartAttribute{{ID: 5}, {ID: 197}, {ID: 198}}}
	base := Result{Source: "/dev/sda", IsDevice: true, Status: "complete", Size: 4, Planned: 4, Read: 4, Before: h, After: h}
	for _, tc := range []struct {
		grade  string
		change func(*Result)
	}{
		{"A", func(*Result) {}}, {"B", func(r *Result) { r.Bins[3] = 1 }},
		{"C", func(r *Result) { r.Bins[4] = 1 }}, {"D", func(r *Result) { r.Bins[4] = 16 }},
		{"D", func(r *Result) { r.Errors = 1 }}, {"F", func(r *Result) { r.Errors = 3 }},
		{"D", func(r *Result) { r.Latest = &disk.SmartHealth{Available: true, Healthy: false} }},
		{"UNKNOWN", func(r *Result) { r.Source = "/dev/sda1" }}, {"UNKNOWN", func(r *Result) { r.Read = 3 }},
		{"UNKNOWN", func(r *Result) { r.After = nil }}, {"UNKNOWN", func(r *Result) { r.Status = "partial" }},
		{"C", func(r *Result) { r.PeakTemp = 58 }}, {"B", func(r *Result) { r.Options.Policy.ReviewSlow = 2; r.Bins[4] = 1 }},
	} {
		r := base
		tc.change(&r)
		if a := r.Assess(); a.Level != tc.grade || len(a.Reasons) == 0 {
			t.Errorf("%s: %+v", tc.grade, a)
		}
	}
	for _, p := range []string{`\\.\PhysicalDrive0`, "/dev/nvme0n1", "/dev/rdisk10"} {
		if !wholeDevice(p) {
			t.Fatal(p)
		}
	}
	for _, p := range []string{`\\.\D:`, "/dev/nvme0n1p1", "/dev/rdisk0s2"} {
		if wholeDevice(p) {
			t.Fatal(p)
		}
	}
}

func TestHealthAndBoundedOutput(t *testing.T) {
	r := Result{IsDevice: true, Before: &disk.SmartHealth{Available: true, Serial: "A", Healthy: true}}
	for _, h := range []*disk.SmartHealth{nil, {Available: true, Healthy: true, Serial: "A", Temperature: 60}, {Serial: "A"}, {Available: true, Serial: "B", Healthy: true}} {
		if r.checkHealth(h) == nil {
			t.Fatalf("accepted %+v", h)
		}
	}
	if r.PeakTemp != 60 {
		t.Fatal(r)
	}
	r = Result{Options: options(), Planned: 4096 * 5000}
	for off := int64(0); off < r.Planned; off += 4096 {
		r.mapBlock(Anomaly{Offset: off, Latency: time.Second})
	}
	if len(r.Alerts) != 64 || len(r.Map) != 512 {
		t.Fatal(len(r.Alerts), len(r.Map))
	}
}

func TestInvalidOptionsAndHooks(t *testing.T) {
	if got := (Options{Mode: "quick"}).planned(4 << 30); got != 1<<30 {
		t.Fatal(got)
	}
	for i := range 4 {
		o := options()
		switch i {
		case 0:
			o.Mode = "write"
		case 1:
			o.Passes = 6
		case 2:
			o.Policy.RejectSlow = -1
		case 3:
			o.SmartInterval = time.Millisecond
		}
		if o.Validate() == nil {
			t.Fatalf("accepted %v", o)
		}
	}
	failure := fmt.Errorf("disk full")
	r := Scan(t.Context(), "a", fixture(t), options(), Hooks{Block: func(a Anomaly) error { return failure }})
	if r.Status != "failed" || r.Error != failure.Error() {
		t.Fatal(r.Error)
	}
	if !reflect.DeepEqual(r.Assess(), r.Grade) {
		t.Fatal("unstable verdict")
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := r.measure(t.Context(), mock(func([]byte, int64) (int, error) { return 0, nil }), Hooks{Wait: func(context.Context) bool { return false }}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDeepResumeSkipsAlreadyCheckedSubregions(t *testing.T) {
	opt := options()
	opt.BlockBytes = 128 << 10
	opt.Mode = "deep"
	r := &Result{Options: opt, Planned: opt.BlockBytes, Attempted: opt.BlockBytes, Alerts: []Anomaly{{Requested: opt.BlockBytes, ReadBytes: opt.BlockBytes, Latency: time.Second}}, Retests: []Anomaly{{Requested: 64 << 10, ReadBytes: 64 << 10}}}
	var offsets []int64
	d := mock(func(b []byte, off int64) (int, error) { offsets = append(offsets, off); return len(b), nil })
	if err := r.measure(t.Context(), d, Hooks{}); err != nil || len(offsets) != 1 || offsets[0] != 64<<10 || len(r.Retests) != 2 {
		t.Fatal(err, offsets, r.Retests)
	}
}

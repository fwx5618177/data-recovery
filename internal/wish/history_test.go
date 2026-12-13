package wish

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/storageplan"
	"data-recovery/internal/volumeload"
)

func TestObservationScopeAndPrivacy(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "private-source")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	create := func(name string) {
		if e := os.WriteFile(filepath.Join(dir, name), []byte("confidential"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	create("secret.xlsx")
	sample := func(path string) (*ObservationLog, error) {
		return Monitor(t.Context(), []string{dir}, 180, path, 1, time.Hour, false)
	}
	if _, e := sample(filepath.Join(dir, "self")); e == nil {
		t.Fatal("included own files")
	}
	h1, h2 := filepath.Join(root, "first"), filepath.Join(root, "second")
	s, e := sample(h1)
	if e != nil || s.Samples != 1 {
		t.Fatal(s, e)
	}
	if _, e = sample(h1); e == nil {
		t.Fatal("overwrite")
	}
	create("additional.txt")
	if _, e = sample(h2); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(h1, ".sample-pending"), []byte("{"), 0600); e != nil {
		t.Fatal(e)
	}
	res, e := History(t.Context(), []string{h2, h1}, 12, "")
	if e != nil || res.Change != 12 || res.Projected || res.TargetBytes != 30 || res.LoadSamples != 0 {
		t.Fatal(res, e)
	}
	f := filepath.Join(h1, "sample-0001.json")
	b, e := os.ReadFile(f)
	if e != nil || bytes.Contains(b, []byte("private-source")) || bytes.Contains(b, []byte("secret.xlsx")) || bytes.Contains(b, []byte("confidential")) {
		t.Fatal("private info leaked", e)
	}
	if e = os.WriteFile(f, bytes.Replace(b, []byte(`"files":1`), []byte(`"files":3`), 1), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = History(t.Context(), []string{h1, h2}, 12, ""); e == nil {
		t.Fatal("tampered snapshot")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = Monitor(ctx, []string{dir}, 180, filepath.Join(root, "cancelled"), 3, time.Hour, false); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestObservedGrowthAndPeak(t *testing.T) {
	now := time.Now()
	rate := 123.0
	inv := &storageplan.Inventory{Bytes: 100, Days: 180, Volumes: []storageplan.Volume{{Identity: "id"}}}
	a := snapshot(inv, nil, now.Add(-30*24*time.Hour))
	inv.Bytes = 200
	b := snapshot(inv, []volumeload.Reading{{Available: true, TotalBps: &rate}, {Available: true, TotalBps: &rate}}, now)
	r, e := trend([]Snapshot{b, a}, 2, "")
	if e != nil || !r.Projected || r.MaxSampleBps == nil || *r.MaxSampleBps != rate || r.TargetBytes != 500 {
		t.Fatal(r, e)
	}
	b.Skipped = 1
	if r, e = trend([]Snapshot{a, b}, 2, ""); e != nil || r.Projected || r.TargetBytes != 250 {
		t.Fatal(r, e)
	}
	b.Scope = "other"
	if _, e = trend([]Snapshot{a, b}, 2, ""); e == nil {
		t.Fatal("mixed scopes")
	}
}

func TestHistoryWithoutHardLinks(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := snapshot(&storageplan.Inventory{Days: 30, Files: 2}, nil, time.Now())
	const name = "sample-0001.json"
	if err = copySnapshotExclusive(root, name, s); err != nil {
		t.Fatal(err)
	}
	s.Files++
	s.Digest = s.integrity()
	if err = copySnapshotExclusive(root, name, s); !errors.Is(err, os.ErrExist) {
		t.Fatal("would replace sample", err)
	}
	got, err := readObservation(root, name)
	if err != nil || got.Files != 2 {
		t.Fatal(got, err)
	}
}

package surfacebatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/surface"
)

func batchFixture(t *testing.T) Request {
	dir := t.TempDir()
	p := Request{Root: filepath.Join(dir, "batch"), Prefix: "<script>", Jobs: 2, Opt: surface.Options{Mode: "random", BlockBytes: 4096, Timeout: time.Second, MaxErrors: 1}}
	for _, name := range []string{"a.img", "b.img", "中文.img"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, make([]byte, 1<<20+9), 0600); err != nil {
			t.Fatal(err)
		}
		p.Paths = append(p.Paths, path)
	}
	return p
}

func TestBatchOrderAndSummary(t *testing.T) {
	p := batchFixture(t)
	p.Serials = []string{"", "", ""}
	var visited [3]bool
	p.Progress = func(i int, r *surface.Result) error { visited[i] = true; return nil }
	b, err := Run(t.Context(), p)
	if err != nil || len(b.Items) != 3 || b.Status != "complete" {
		t.Fatal(b, err)
	}
	for i, item := range b.Items {
		if !visited[i] || !item.FullRead || item.Grade.Level != "UNKNOWN" || filepath.Base(p.Paths[i]) != filepath.Base(item.Source) {
			t.Fatal(i, item)
		}
	}
	summary, err := os.ReadFile(filepath.Join(p.Root, "summary.html"))
	if err != nil || strings.Contains(string(summary), "<script>") || !strings.Contains(string(summary), "中文.img") {
		t.Fatal(err, string(summary))
	}
	status, err := Status(p.Root)
	if err != nil || status.Status != "complete" || len(status.Progress) != 3 {
		t.Fatal(err, status)
	}
	if _, err := Control("task-pause", p.Root); err == nil {
		t.Fatal("completed task paused")
	}
	if v, err := Control("task-list", filepath.Dir(p.Root)); err != nil || len(v.([]*TaskInfo)) != 1 {
		t.Fatal(v, err)
	}
}

func TestTaskPauseContinueCancel(t *testing.T) {
	p := batchFixture(t)
	p.Jobs = 1
	started, release := make(chan bool, 1), make(chan bool)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	p.Progress = func(i int, r *surface.Result) error {
		if i == 0 && r.Blocks == 0 && r.Status == "running" {
			started <- true
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
			}
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, err := Run(ctx, p); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check := func(action, status string) {
		t.Helper()
		if _, err := Control(action, p.Root); err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			s, err := Status(p.Root)
			if err != nil {
				t.Fatal(err)
			}
			if s.Status == status {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("timeout", action)
	}
	check("task-pause", "paused")
	check("task-resume", "running")
	check("task-pause", "paused")
	close(release)
	check("task-cancel", "cancelled")
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRejectInvalidRequests(t *testing.T) {
	p := batchFixture(t)
	for _, edit := range []func(*Request){
		func(p *Request) { p.Paths = []string{p.Paths[0], p.Paths[0]} },
		func(p *Request) { p.Serials = []string{"a", "b", "a"} },
		func(p *Request) { p.Serials = []string{"a"} },
		func(p *Request) { p.Jobs = 17 },
		func(p *Request) { p.Paths = []string{"--bad"} },
	} {
		v := p
		edit(&v)
		if err := v.Validate(); err == nil {
			t.Fatal("invalid plan", v)
		}
	}
	if _, err := os.Stat(p.Root); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestBatchDeviceIDDoesNotReplaceASerial(t *testing.T) {
	const id1 = "123456781234123412341234567890ab"
	const id2 = "123456781234123412341234567890cd"
	p := batchFixture(t)
	img := p.Paths[0]
	p.Paths = []string{`\\.\PhysicalDrive1`, `\\.\D:`, img}
	p.Serials = []string{"SN-1", "", ""}
	p.DeviceIDs = []string{id1, id2, ""}
	if err := checkDeviceIDs(p.Paths, p.DeviceIDs); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{id1, id1, ""}, {id1, id2, id2}, {id1}, {"D:", id2, ""}} {
		if err := checkDeviceIDs(p.Paths, bad); err == nil {
			t.Fatal("bad device pins", bad)
		}
	}
	if a, b := p.optionsAt(0), p.optionsAt(1); a.Serial != "SN-1" || a.DeviceID != id1 || b.DeviceID != id2 || b.Serial != "" {
		t.Fatal("pin mismatch", a, b)
	}
	original := batchPlan{Paths: p.Paths, DeviceIDs: p.DeviceIDs}
	digest, _, err := planDigest(&original)
	if err != nil {
		t.Fatal(err)
	}
	original.DeviceIDs = []string{id2, id1, ""}
	if changed, _, err := planDigest(&original); err != nil || changed == digest {
		t.Fatal("plan digest ignored swapped devices", err)
	}
	r := &surface.Result{ID: "disk2", IsDevice: true, Source: p.Paths[1], Size: 4096, Options: p.optionsAt(1), Pass: 1, Status: "cancelled", Fingerprint: "win:" + id2}
	if step, err := classify(step{}, &p, 1, r.ID, r); err != nil || step.Action != "resumed" {
		t.Fatal(step, err)
	}
	r.Fingerprint = "win:" + id1
	if _, err := classify(step{}, &p, 1, r.ID, r); err == nil {
		t.Fatal("accepted checkpoint for a different device")
	}
}

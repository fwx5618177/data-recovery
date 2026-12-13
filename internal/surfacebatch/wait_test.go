package surfacebatch

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/surface"
)

func TestWaitPinnedTask(t *testing.T) {
	p := batchFixture(t)
	if _, err := Run(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	current, err := Status(p.Root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Wait(t.Context(), p.Root, "other"); err == nil {
		t.Fatal("wrong task")
	}
	if result, e := Wait(t.Context(), p.Root, current.ID); e != nil || len(result.Items) != 3 {
		t.Fatal(result, e)
	}
	dir := t.TempDir()
	current.Items, current.Progress = nil, nil
	for _, status := range []string{"paused", "running", "stale", "cancelled", "failed", "other"} {
		current.Status = status
		current.Updated = time.Now()
		if err = surface.SaveJSON(filepath.Join(dir, "task.json"), current); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Millisecond)
		info, e := Wait(ctx, dir, current.ID)
		cancel()
		switch status {
		case "running":
			if !errors.Is(e, context.DeadlineExceeded) || info == nil || info.Status != "running" {
				t.Fatal(info, e)
			}
		case "other":
			if e == nil {
				t.Fatal("unknown task state")
			}
		default:
			if e != nil || info.Status != status {
				t.Fatal(info, e)
			}
		}
	}
}

func TestWaitRejectsInconsistentFinalIndex(t *testing.T) {
	p := batchFixture(t)
	p.Paths = p.Paths[:1]
	if _, err := Run(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	header, err := Status(p.Root)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(p.Root, "index.json")
	raw := mustRead(t, index)
	for name, alter := range map[string]func(*Batch){
		"status":             func(b *Batch) { b.Status = "failed" },
		"error":              func(b *Batch) { b.Error = "unavailable" },
		"root":               func(b *Batch) { b.Output += ".other" },
		"location":           func(b *Batch) { b.Items[0].Directory += ".other" },
		"missing":            func(b *Batch) { b.Items = nil },
		"failed measurement": func(b *Batch) { b.Items[0].Status = "failed" },
		"risk":               func(b *Batch) { b.Items[0].Risk = true },
	} {
		t.Run(name, func(t *testing.T) {
			var b Batch
			if e := json.Unmarshal(raw, &b); e != nil {
				t.Fatal(e)
			}
			alter(&b)
			if e := surface.SaveJSON(index, b); e != nil {
				t.Fatal(e)
			}
			if _, e := Wait(t.Context(), p.Root, header.ID); e == nil {
				t.Fatal("accepted inconsistent final index")
			}
		})
	}
}

func TestWaitOfflineReportCanDescribeFailedRead(t *testing.T) {
	p := batchFixture(t)
	p.Paths = []string{filepath.Join(filepath.Dir(p.Root), "missing.img")}
	if b, err := Run(t.Context(), p); err == nil || b == nil || b.Status != "failed" {
		t.Fatal(b, err)
	}
	auditOK(t, p.Root, "")
	off := Request{Offline: true, Root: p.Root + "-offline", Prefix: "HDD", Paths: []string{filepath.Join(p.Root, "001", "result.json")}, Jobs: 1}
	if _, err := Run(t.Context(), off); err != nil {
		t.Fatal(err)
	}
	info, err := Status(off.Root)
	if err != nil {
		t.Fatal(err)
	}
	if result, e := Wait(t.Context(), off.Root, info.ID); e != nil || result.Status != "complete" || result.Items[0].Status != "failed" {
		t.Fatal(result, e)
	}
	auditOK(t, off.Root, "")
}

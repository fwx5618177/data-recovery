package appcore

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
)

func surfaceFixture(t *testing.T) (*App, SurfaceRequest) {
	t.Helper()
	a := appWithStore(t, t.TempDir())
	t.Cleanup(a.shutdownSurface)
	request := SurfaceRequest{
		Source: filepath.Join(t.TempDir(), "source.img"), Output: t.TempDir(),
		Mode: "deep", Passes: 2, BlockKiB: 16, TimeoutSec: 10,
		MaxErrors: 16, SmartIntervalSec: 60, Policy: surface.Policy{}.Effective(),
	}
	checkSession(t, os.WriteFile(request.Source, bytes.Repeat([]byte{9}, 256<<10+3), 0600))
	return a, request
}

func awaitSurface(t *testing.T, a *App) *SurfaceStatus {
	t.Helper()
	select {
	case <-a.surfaceTask.done:
		return a.GetSurfaceTask()
	case <-time.After(5 * time.Second):
		t.Fatal("surface scan did not finish")
		return nil
	}
}

func TestSurfaceTaskAndOfflineReport(t *testing.T) {
	a, req := surfaceFixture(t)
	task, err := a.StartSurfaceTask(req)
	checkSession(t, err)
	if task.State != "running" || task.Directory == req.Output {
		t.Fatalf("unexpected start %+v", task)
	}
	a.StopSurfaceTask("previous")
	s := awaitSurface(t, a)
	if s.State != "completed" || s.Error != "" || s.Result == nil || !s.Result.FullRead() ||
		s.Result.Pass != 2 || len(s.Result.History) != 1 || s.Result.Grade.Level != "UNKNOWN" ||
		s.Report == "" || s.Checkpoint != "" || len(s.Result.Map) != 17 {
		t.Fatalf("unexpected result %+v %+v", s, s.Result)
	}
	for _, f := range []string{"progress.json", "result.json", "blocks.jsonl", "pass-02-blocks.jsonl", "anomalies.jsonl", "report.html"} {
		if surfaceFile(s.Directory, f) == "" {
			t.Errorf("missing %s", f)
		}
	}
	checkSession(t, os.Rename(req.Source, req.Source+".offline"))
	path := filepath.Join(s.Directory, "result.json")
	r, err := a.LoadSurfaceReport(path)
	checkSession(t, err)
	if !r.FullRead() || r.Grade.Level != "UNKNOWN" {
		t.Fatal("invalid offline report")
	}
	dir, err := a.ExportSurfaceReport(path, req.Output, false)
	checkSession(t, err)
	if dir == s.Directory || surfaceFile(dir, "report.html") == "" {
		t.Fatal("offline report missing")
	}
	if _, err = a.LoadSurfaceCheckpoint(path); err == nil {
		t.Fatal("cannot resume completed report")
	}
}

func TestSurfaceCheckpointRequiresExplicitSource(t *testing.T) {
	a, req := surfaceFixture(t)
	req.Mode = "random"
	opt, err := req.options()
	checkSession(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := filepath.Join(req.Output, "interrupted")
	interrupted, _ := surface.Run(ctx, "test", req.Source, dir, opt, false, surface.Hooks{
		Block: func(surface.Anomaly) error { cancel(); return nil },
	})
	if interrupted == nil || interrupted.Status != "cancelled" || interrupted.Attempted == 0 {
		t.Fatalf("unexpected cancellation %+v", interrupted)
	}
	config, err := a.LoadSurfaceCheckpoint(filepath.Join(dir, "progress.json"))
	checkSession(t, err)
	if config.Source != "" || config.Output != "" || config.Mode != req.Mode || config.Policy != req.Policy {
		t.Fatalf("invalid config %+v", config)
	}
	if _, err = a.StartSurfaceTask(*config); err == nil {
		t.Fatal("implicit source accepted")
	}
	config.Source, config.Output = req.Source, req.Output
	_, err = a.StartSurfaceTask(*config)
	checkSession(t, err)
	s := awaitSurface(t, a)
	if s.State != "completed" || s.Result == nil || !s.Result.FullRead() || s.Result.Pass != 2 || s.Directory == dir {
		t.Fatalf("bad resume %+v %+v", s, s.Result)
	}
}

func TestSurfaceGuardAndImmutableProgress(t *testing.T) {
	a, req := surfaceFixture(t)
	bad := req
	bad.BlockKiB = 1 << 54
	if _, err := a.StartSurfaceTask(bad); err == nil {
		t.Fatal("block overflow accepted")
	}
	bad = req
	bad.Policy.RejectSlow = -1
	if _, err := a.StartSurfaceTask(bad); err == nil {
		t.Fatal("invalid policy accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &surfaceTask{SurfaceStatus: SurfaceStatus{State: "running", ID: "one"}, cancel: cancel, done: make(chan struct{})}
	defer close(task.done)
	a.surfaceTask = task
	if _, err := a.StartSurfaceTask(req); err == nil {
		t.Fatal("concurrent scan accepted")
	}
	if err := a.StartScan(req.Source, "full"); err == nil {
		t.Fatal("concurrent file scan accepted")
	}
	if _, err := a.StartRecoveryTask([]string{"unused"}, req.Output, true, false); err == nil {
		t.Fatal("concurrent recovery accepted")
	}
	v := &surface.Result{Map: []int{1, 3}, Segments: []surface.Segment{{ReadBytes: 4}}}
	checkSession(t, a.publishSurface(task, 0, v))
	v.Map[0] = 4
	v.Segments[0].ReadBytes++
	snap := a.GetSurfaceTask()
	if snap.Result.Map[0] != 1 || snap.Result.Segments[0].ReadBytes != 4 {
		t.Fatal("mutable snapshot")
	}
	_, err := json.Marshal(snap)
	checkSession(t, err)
	a.StopSurfaceTask("stale")
	if ctx.Err() != nil {
		t.Fatal("stale stop applied")
	}
	a.StopSurfaceTask("one")
	if ctx.Err() == nil || a.GetSurfaceTask().State != "stopping" {
		t.Fatal("stop ignored")
	}
}

func TestSurfaceExplicitBatch(t *testing.T) {
	a, req := surfaceFixture(t)
	second := filepath.Join(req.Output, "second.img")
	checkSession(t, os.WriteFile(second, bytes.Repeat([]byte{1}, 1<<20), 0600))
	req.Jobs = 2
	req.Targets = []SurfaceTarget{{Source: req.Source}, {Source: second}}
	if _, err := a.StartSurfaceTask(req); err == nil {
		t.Fatal("ambiguous single + batch allowed")
	}
	req.Source = ""
	req.Targets[1].Source = req.Targets[0].Source
	if _, err := a.StartSurfaceTask(req); err == nil {
		t.Fatal("accepted duplicate source")
	}
	req.Targets[1].Source = second
	task, err := a.StartSurfaceTask(req)
	checkSession(t, err)
	if err := a.PauseSurfaceTask("stale", true); err == nil {
		t.Fatal("accepted stale pause")
	}
	s := awaitSurface(t, a)
	if s.State != "completed" || len(s.Entries) != 2 || s.Report == "" || filepath.Base(s.Report) != "summary.html" {
		t.Fatalf("bad batch %+v", s)
	}
	for i, entry := range s.Entries {
		if task.Entries[i].Result != nil {
			t.Fatal("mutated a previously returned snapshot")
		}
		if entry.Source != req.Targets[i].Source || entry.Result == nil || !entry.Result.FullRead() || entry.Result.Grade.Level != "UNKNOWN" || entry.Error != "" {
			t.Fatalf("bad item %+v", entry)
		}
		if surfaceFile(entry.Directory, "result.json") == "" {
			t.Fatalf("missing result at %s", entry.Directory)
		}
	}
	if err := a.PauseSurfaceTask(task.ID, true); err == nil {
		t.Fatal("accepted pause after completion")
	}
}

func TestSurfaceWholeBatchReviewAndResume(t *testing.T) {
	a, req := surfaceFixture(t)
	b := filepath.Join(req.Output, "second.img")
	checkSession(t, os.WriteFile(b, bytes.Repeat([]byte{17}, 3<<20), 0600))
	opts, err := req.options()
	checkSession(t, err)
	opts.Passes = 1
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	old := filepath.Join(req.Output, "old")
	stopped, err := surfacebatch.Run(ctx, surfacebatch.Request{
		Root: old, Paths: []string{req.Source, b}, Prefix: "case", Jobs: 1, Opt: opts,
		Progress: func(i int, r *surface.Result) error {
			if i == 0 && r.Status == "complete" {
				cancel()
			}
			return nil
		},
	})
	if err == nil || stopped == nil || stopped.Status != "cancelled" {
		t.Fatalf("batch not interrupted %+v %v", stopped, err)
	}
	planFile := filepath.Join(old, "plan.json")
	original, err := os.ReadFile(planFile)
	checkSession(t, err)
	checkSession(t, os.Rename(req.Source, req.Source+".removed"))
	review, err := a.LoadSurfaceBatchPlan(old)
	checkSession(t, err)
	if len(review.Sources) != 2 || len(review.Request.Targets) > 0 || review.Request.Source != "" || review.Request.Output != "" || review.Request.ResumeBatch != old {
		t.Fatalf("unsafe preview %+v", review)
	}
	config := review.Request
	config.Output = req.Output
	if _, err = a.StartSurfaceTask(config); err == nil {
		t.Fatal("starting without confirming sources")
	}
	config.Targets = []SurfaceTarget{review.Sources[1], review.Sources[0]}
	if _, err = a.StartSurfaceTask(config); err == nil {
		t.Fatal("wrong source order accepted")
	}
	config.Targets = review.Sources
	config.ResumeFrom = filepath.Join(old, "001", "progress.json")
	if _, err = a.StartSurfaceTask(config); err == nil {
		t.Fatal("ambiguous resume accepted")
	}
	config.ResumeFrom = ""
	config.Output = old
	if _, err = a.StartSurfaceTask(config); err == nil {
		t.Fatal("output within original batch accepted")
	}
	config.Output = req.Output
	_, err = a.StartSurfaceTask(config)
	checkSession(t, err)
	s := awaitSurface(t, a)
	if s.State != "completed" || s.Directory == old || len(s.Entries) != 2 || s.Report == "" {
		t.Fatalf("resume failed %+v", s)
	}
	for i, entry := range s.Entries {
		if entry.Error != "" || entry.Result == nil || !entry.Result.FullRead() {
			t.Fatalf("entry %d %+v", i, entry)
		}
	}
	if s.Entries[0].Disposition != "reused" || s.Entries[0].PreviousDirectory == "" {
		t.Fatal("completed result not reused")
	}
	if s.Entries[1].Disposition != "pending" {
		t.Fatalf("unexpected disposition %q", s.Entries[1].Disposition)
	}
	saved, err := os.ReadFile(planFile)
	checkSession(t, err)
	if !bytes.Equal(original, saved) {
		t.Fatal("old plan changed")
	}
	if _, err = a.LoadSurfaceBatchPlan(s.Directory); err == nil {
		t.Fatal("accepted completed batch")
	}
}

func TestSurfaceCustomCLICheckpoint(t *testing.T) {
	a, req := surfaceFixture(t)
	opt, err := req.options()
	checkSession(t, err)
	opt.Passes = 1
	opt.Timeout = 955*time.Millisecond + 17*time.Nanosecond
	opt.SmartInterval = 1799 * time.Millisecond
	opt.LimitBytes = 128 << 10
	opt.Policy = surface.Policy{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	old := filepath.Join(req.Output, "checkpoint")
	interrupted, _ := surface.Run(ctx, "CLI", req.Source, old, opt, false, surface.Hooks{Block: func(surface.Anomaly) error { cancel(); return nil }})
	if interrupted == nil || interrupted.Status != "cancelled" {
		t.Fatal(interrupted)
	}
	config, err := a.LoadSurfaceCheckpoint(filepath.Join(old, "progress.json"))
	checkSession(t, err)
	if config.TimeoutSec != opt.Timeout.Seconds() || config.LimitBytes != opt.LimitBytes || config.Policy != opt.Policy.Effective() {
		t.Fatal(config)
	}
	config.Source, config.Output = req.Source, req.Output
	_, err = a.StartSurfaceTask(*config)
	checkSession(t, err)
	s := awaitSurface(t, a)
	if s.State != "completed" || s.Result == nil || s.Result.Status != "partial" || s.Result.Options.Timeout != opt.Timeout || s.Result.Planned != opt.LimitBytes || s.Result.Read != opt.LimitBytes || s.Result.Options.SmartInterval != opt.SmartInterval {
		t.Fatalf("precision or range lost %+v %+v", s, s.Result)
	}
}

func TestSurfaceSingleBatchRecoveryBeforeFirstCheckpoint(t *testing.T) {
	a, req := surfaceFixture(t)
	opt, err := req.options()
	checkSession(t, err)
	old := filepath.Join(req.Output, "single")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	original := filepath.Join(req.Output, "original")
	first, _ := surface.Run(ctx, "HDD-01", req.Source, original, opt, false, surface.Hooks{
		Block: func(surface.Anomaly) error { cancel(); return nil },
	})
	if first == nil || first.Status != "cancelled" {
		t.Fatal(first)
	}
	// Reuse the cancelled context to interrupt the next attempt before it
	// writes progress. Its saved seed must be enough to recover independently.
	opt.ResumeFrom = filepath.Join(original, "progress.json")
	b, err := surfacebatch.Run(ctx, surfacebatch.Request{
		Root: old, Paths: []string{req.Source}, Prefix: "HDD", Jobs: 1, Opt: opt,
	})
	if b == nil || b.Status != "cancelled" || err == nil {
		t.Fatalf("interruption failed: %+v %v", b, err)
	}
	checkSession(t, os.Rename(original, original+"-offline"))
	preview, err := a.LoadSurfaceBatchPlan(old)
	checkSession(t, err)
	resume := preview.Request
	resume.Output = req.Output
	if _, err = a.StartSurfaceTask(resume); err == nil {
		t.Fatal("implicit single source accepted")
	}
	resume.Targets = preview.Sources
	_, err = a.StartSurfaceTask(resume)
	checkSession(t, err)
	done := awaitSurface(t, a)
	if done.State != "completed" || len(done.Entries) != 1 || done.Entries[0].Result == nil || !done.Entries[0].Result.FullRead() || done.Entries[0].Disposition != "resumed" {
		t.Fatalf("single batch recovery failed: %+v", done)
	}
}

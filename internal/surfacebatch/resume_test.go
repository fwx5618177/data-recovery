package surfacebatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/surface"
)

func interruptBatch(t *testing.T, p Request, item, pass int, status string) *Batch {
	t.Helper()
	p.Jobs = 1
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.Progress = func(i int, r *surface.Result) error {
		if i == item && r.Pass == pass && r.Status == status {
			if _, err := LoadPlan(p.Root); err == nil {
				t.Error("accepted an active batch")
			}
			cancel()
		}
		return nil
	}
	b, err := Run(ctx, p)
	if b == nil || b.Status != "cancelled" || !errors.Is(err, context.Canceled) {
		t.Fatalf("interruption failed: %v %v", b, err)
	}
	return b
}

func continueBatch(p Request) Request {
	return Request{ResumeBatch: p.Root, Root: p.Root + "-next", Jobs: 1, Paths: p.Paths}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestResumeBatchInOrder(t *testing.T) {
	p := batchFixture(t)
	p.Opt.Passes = 2
	p.Serials = []string{"", "", ""}
	b := interruptBatch(t, p, 1, 2, "running")
	if len(b.Items) != 2 {
		t.Fatal(b)
	}
	old := filepath.Join(p.Root, "002", "progress.json")
	prev := mustRead(t, old)
	// Reusing a finished report must not need its source.
	if err := os.Remove(p.Paths[0]); err != nil {
		t.Fatal(err)
	}
	plan, err := LoadPlan(p.Root)
	if err != nil || plan.Opt != p.Opt || plan.Prefix != p.Prefix || len(plan.Paths) != 3 {
		t.Fatal(err, plan)
	}
	next := continueBatch(p)
	var seen [3]int
	next.Progress = func(i int, r *surface.Result) error {
		if r.Status == "running" {
			if _, err := LoadPlan(p.Root); err == nil {
				t.Error("allowed two recoveries at once")
			}
			seen[i]++
		}
		return nil
	}
	b, err = Run(t.Context(), next)
	if err != nil || b.Status != "complete" || len(b.Items) != 3 || seen[0] != 0 || seen[1] != 1 || seen[2] != 2 {
		t.Fatal(b, seen, err)
	}
	for i, want := range []string{"reused", "resumed", "pending"} {
		it := b.Items[i]
		if it.Disposition != want || it.Pass != 2 || !it.FullRead || it.PreviousDirectory == "" {
			t.Fatal(it)
		}
		r, err := surface.Load(filepath.Join(it.Directory, "result.json"))
		if err != nil || r.Pass != 2 || len(r.History) != 1 {
			t.Fatal(err, r)
		}
	}
	if !bytes.Equal(mustRead(t, old), prev) {
		t.Fatal("old progress modified")
	}
	if _, err = os.Stat(filepath.Join(next.Root, "001", "blocks.jsonl")); !os.IsNotExist(err) {
		t.Fatal("re-read completed item", err)
	}
	if _, err = LoadPlan(next.Root); err == nil {
		t.Fatal("resumed a completed batch")
	}
}

func TestResumeRoundBoundaryAndRepeatedInterruption(t *testing.T) {
	p := batchFixture(t)
	p.Opt.Passes = 2
	interruptBatch(t, p, 1, 1, "complete")
	q := continueBatch(p)
	// Cancel before the second source gets another turn. The completed round
	// must be in q's own immutable carry, independent of the earlier folder.
	interruptBatch(t, q, 0, 2, "complete")
	if err := os.Rename(p.Root, p.Root+"-moved"); err != nil {
		t.Fatal(err)
	}
	next := continueBatch(q)
	b, err := Run(t.Context(), next)
	if err != nil || len(b.Items) != 3 || b.Items[1].Disposition != "resumed" || b.Items[1].Pass != 2 {
		t.Fatal(b, err)
	}
	if _, err = os.Stat(filepath.Join(next.Root, "002", "pass-02-blocks.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(next.Root, "002", "blocks.jsonl")); !os.IsNotExist(err) {
		t.Fatal("repeated first round", err)
	}
}

func TestSingleCheckpointSurvivesInterruptionBeforeFirstProgress(t *testing.T) {
	p := batchFixture(t)
	p.Opt.Passes = 2
	interruptBatch(t, p, 1, 1, "complete")
	original := filepath.Join(p.Root, "002", "progress.json")
	data := mustRead(t, original)
	q := Request{Root: p.Root + "-single", Jobs: 1, Prefix: "NEW", Paths: p.Paths[1:2], Opt: p.Opt}
	q.Opt.ResumeFrom = original
	wrong := q
	wrong.Paths = p.Paths[:1]
	if err := wrong.Validate(); err == nil {
		t.Fatal("checkpoint accepted for another image")
	}
	check := func(b *Batch, err error) {
		t.Helper()
		if err != nil || b == nil || len(b.Items) != 1 || b.Items[0].ID != "NEW-01" || b.Items[0].Disposition != "resumed" || b.Items[0].Pass != 2 || !b.Items[0].FullRead {
			t.Fatal(b, err)
		}
		if _, err := os.Stat(filepath.Join(b.Output, "001", "blocks.jsonl")); !os.IsNotExist(err) {
			t.Fatal("first pass repeated", err)
		}
	}
	direct := q
	direct.Root += "-direct"
	direct.Progress = func(_ int, _ *surface.Result) error {
		if _, err := surface.LoadCheckpoint(original); err == nil {
			t.Error("single checkpoint was not locked while in use")
		}
		return nil
	}
	check(Run(t.Context(), direct))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	b, err := Run(ctx, q)
	if !errors.Is(err, context.Canceled) || b == nil || len(b.Items) != 0 {
		t.Fatal(b, err)
	}
	if !bytes.Equal(mustRead(t, original), data) {
		t.Fatal("original checkpoint changed")
	}
	if err := os.Rename(p.Root, p.Root+"-offline"); err != nil {
		t.Fatal(err)
	}
	// Simulate death after the next round opened its logs but before its
	// first progress update. A nonempty log, however, is ambiguous.
	if err := os.Mkdir(filepath.Join(q.Root, "001"), 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(q.Root, "001", "pass-02-blocks.jsonl")
	if err := os.WriteFile(log, []byte("unknown"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := continueBatch(q).Validate(); err == nil {
		t.Fatal("ignored a nonempty log without a committed checkpoint")
	}
	if err := os.Truncate(log, 0); err != nil {
		t.Fatal(err)
	}
	check(Run(t.Context(), continueBatch(q)))
}

func TestLoadPlanNormalizesLegacySingleSerial(t *testing.T) {
	p := batchFixture(t)
	dir := t.TempDir()
	lock, err := surface.ClaimDirectory(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// This is plan metadata only. No physical device is opened or queried.
	plan := batchPlan{Schema: planSchema, Prefix: "HDD", Paths: []string{`\\.\PhysicalDrive99999999`}, Images: []imageStamp{{}}, Opt: p.Opt, Jobs: 1}
	plan.Opt.Serial = "SN-01"
	load := func() (Request, error) {
		t.Helper()
		digest, _, err := planDigest(&plan)
		if err != nil {
			t.Fatal(err)
		}
		task := TaskInfo{ID: "test", Schema: taskSchema, Status: "cancelled", Requested: 1, PlanSHA256: digest}
		if err := surface.SaveJSON(filepath.Join(dir, "plan.json"), plan); err != nil {
			t.Fatal(err)
		}
		if err := surface.SaveJSON(filepath.Join(dir, "task.json"), task); err != nil {
			t.Fatal(err)
		}
		return LoadPlan(dir)
	}
	info, err := load()
	if err != nil || len(info.Serials) != 1 || info.Serials[0] != "SN-01" {
		t.Fatal(info, err)
	}
	plan.Serials = []string{"SN-02"}
	if _, err := load(); err == nil {
		t.Fatal("accepted conflicting device serials")
	}
}

func TestResumeRejectChangedPlanAndAmbiguousSources(t *testing.T) {
	p := batchFixture(t)
	interruptBatch(t, p, 0, 1, "running")
	for _, edit := range []func(*Request){
		func(v *Request) { v.Paths = []string{p.Paths[1], p.Paths[0], p.Paths[2]} },
		func(v *Request) { v.Paths = p.Paths[:2] },
		func(v *Request) { v.Root = filepath.Join(p.Root, "nested") },
		func(v *Request) { v.Opt.ResumeFrom = "progress.json" },
		func(v *Request) { v.Offline = true },
	} {
		next := continueBatch(p)
		edit(&next)
		if _, err := Run(t.Context(), next); err == nil {
			t.Fatal("unsafe resume accepted")
		}
		if _, err := os.Stat(next.Root); !os.IsNotExist(err) {
			t.Fatal("created output", err)
		}
	}
	plan := filepath.Join(p.Root, "plan.json")
	before := mustRead(t, plan)
	if err := os.WriteFile(plan, bytes.Replace(before, []byte("random"), []byte("deep"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlan(p.Root); err == nil {
		t.Fatal("mutated plan accepted")
	}
}

func TestResumeKeepsFailureAndDetectsQueuedImageChange(t *testing.T) {
	p := batchFixture(t)
	if err := os.Remove(p.Paths[0]); err != nil {
		t.Fatal(err)
	}
	interruptBatch(t, p, 1, 1, "running")
	for _, i := range []int{0, 2} {
		if err := os.WriteFile(p.Paths[i], []byte("replacement"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	next := continueBatch(p)
	b, err := Run(t.Context(), next)
	if err == nil || b.Status != "failed" || len(b.Items) != 3 || b.Items[0].Disposition != "blocked" || !b.Items[1].FullRead || b.Items[2].Status != "failed" {
		t.Fatal(err, b)
	}
	for _, i := range []int{0, 2} {
		if _, err = os.Stat(filepath.Join(b.Items[i].Directory, "blocks.jsonl")); !os.IsNotExist(err) {
			t.Fatal("read changed or failed source")
		}
	}
}

func interruptedWithoutFinalIndex(t *testing.T) Request {
	t.Helper()
	p := batchFixture(t)
	interruptBatch(t, p, 0, 1, "running")
	// Simulate an abrupt process exit after a committed running checkpoint, with
	// no result.json, no final index and no cleaned up task status.
	root := p.Root
	for _, name := range []string{"index.json", "001/result.json"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"task.json", "001/progress.json"} {
		path := filepath.Join(root, name)
		raw := bytes.Replace(mustRead(t, path), []byte(`"status":"cancelled"`), []byte(`"status":"running"`), 1)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}
func TestStaleBatchBlocksUncommittedReadError(t *testing.T) {
	p := interruptedWithoutFinalIndex(t)
	if err := surface.SaveJSON(filepath.Join(p.Root, "001", "anomalies.jsonl"), surface.Anomaly{Offset: 0, Requested: 4096, Error: "test I/O failure"}); err != nil {
		t.Fatal(err)
	}
	if _, err := surface.LoadCheckpoint(filepath.Join(p.Root, "001", "progress.json")); err == nil {
		t.Fatal("single drive retried after uncommitted error")
	}
	b, err := Run(t.Context(), continueBatch(p))
	if err == nil || b == nil || len(b.Items) != 3 || b.Items[0].Disposition != "blocked" || !b.Items[1].FullRead || !b.Items[2].FullRead {
		t.Fatalf("wrong outcome: %#v %v", b, err)
	}
}
func TestResumeStaleBatchFromLastPublishedProgress(t *testing.T) {
	p := interruptedWithoutFinalIndex(t)
	b, err := Run(t.Context(), continueBatch(p))
	if err != nil || b.Status != "complete" || b.Items[0].Disposition != "resumed" {
		t.Fatal(err, b)
	}
}

func TestLargeIndexStatus(t *testing.T) {
	dir := t.TempDir()
	task := TaskInfo{ID: "test", Schema: taskSchema, Status: "complete", Requested: 1024, Output: dir}
	if err := surface.SaveJSON(filepath.Join(dir, "task.json"), task); err != nil {
		t.Fatal(err)
	}
	b := Batch{Schema: "data-recovery.batch/v1", Requested: 1024, Items: make([]Item, 1024), Output: dir, Status: "complete"}
	for i := range b.Items {
		b.Items[i] = Item{ID: fmt.Sprintf("entry-%d", i+1), Source: "source", Status: "failed", Directory: filepath.Join(dir, fmt.Sprintf("%03d", i+1)), Error: strings.Repeat("x", 1200)}
	}
	path := filepath.Join(dir, "index.json")
	if err := surface.SaveJSON(path, b); err != nil {
		t.Fatal(err)
	}
	info, err := Status(dir)
	if err != nil || len(info.Items) != 1024 {
		t.Fatal(err)
	}
	if err = os.Truncate(path, maxIndexBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err = Status(dir); err == nil {
		t.Fatal("oversized index silently accepted")
	}
	if err = os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Status(dir); err == nil {
		t.Fatal("invalid index silently accepted")
	}
}

func TestResumeValidatesSnapshot(t *testing.T) {
	p := batchFixture(t)
	interruptBatch(t, p, 0, 1, "running")
	for _, name := range []string{"001/progress.json", "001/result.json"} {
		path := filepath.Join(p.Root, name)
		var r surface.Result
		if err := json.Unmarshal(mustRead(t, path), &r); err != nil {
			t.Fatal(err)
		}
		r.Source = p.Paths[2]
		if err := surface.SaveJSON(path, &r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Run(t.Context(), continueBatch(p)); err == nil {
		t.Fatal("wrong source accepted")
	}
}

func TestQueuedImageReplacementPreservingTimeAndLength(t *testing.T) {
	p := batchFixture(t)
	interruptBatch(t, p, 0, 1, "running")
	path := p.Paths[2]
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, original.Size()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, original.ModTime(), original.ModTime()); err != nil {
		t.Fatal(err)
	}
	b, err := Run(t.Context(), continueBatch(p))
	if err == nil || b == nil || b.Items[2].Status != "failed" || b.Items[2].ReadBytes != 0 {
		t.Fatal("queued replacement was opened", err, b)
	}
}

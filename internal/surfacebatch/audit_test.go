package surfacebatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/surface"
)

func auditOK(t *testing.T, dir, digest string) *AuditResult {
	t.Helper()
	result, err := Audit(t.Context(), dir, digest)
	if err != nil || !result.Intact || result.Pinned != (digest != "") || len(result.Digest) != 64 {
		t.Fatal(result, err)
	}
	prior := ""
	for _, file := range result.Files {
		if file.Path <= prior || !filepath.IsLocal(file.Path) || len(file.SHA256) != 64 {
			t.Fatal(file)
		}
		prior = file.Path
	}
	return result
}

func TestAuditNativeOfflineAndPin(t *testing.T) {
	p := batchFixture(t)
	p.Opt.Passes = 2
	if _, err := Run(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for _, src := range p.Paths {
		if err := os.Remove(src); err != nil {
			t.Fatal(err)
		}
	}
	r := auditOK(t, p.Root, "")
	auditOK(t, p.Root, r.Digest)
	if len(r.Files) != 4+3*9 {
		t.Fatal(r.Files)
	}
	if _, e := Audit(t.Context(), p.Root, strings.Repeat("0", 64)); e == nil {
		t.Fatal("wrong pin")
	}
	off := Request{Offline: true, Root: p.Root + "-offline", Prefix: "HDD", Paths: []string{filepath.Join(p.Root, "001", "result.json")}, Jobs: 1}
	if _, err := Run(t.Context(), off); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.Root, p.Root+"-moved"); err != nil {
		t.Fatal(err)
	}
	auditOK(t, p.Root+"-moved", r.Digest)
	offline := auditOK(t, off.Root, "")
	if len(offline.Files) != 5 || len(offline.Warnings) < 2 {
		t.Fatal(offline)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := Audit(ctx, off.Root, ""); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestAuditDetectsEvidenceChanges(t *testing.T) {
	p := batchFixture(t)
	p.Paths = p.Paths[:1]
	p.Opt.Passes = 2
	if _, err := Run(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	r := auditOK(t, p.Root, "")
	for _, f := range r.Files {
		path := filepath.Join(p.Root, f.Path)
		data := mustRead(t, path)
		if err := os.WriteFile(path, append(data, ' '), 0600); err != nil {
			t.Fatal(err)
		}
		if _, e := Audit(t.Context(), p.Root, ""); e == nil {
			t.Errorf("accepted edited %s", path)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	index := filepath.Join(p.Root, "index.json")
	raw := mustRead(t, index)
	var b Batch
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	b.Items[0].ReadBytes++
	if err := surface.SaveJSON(index, b); err != nil {
		t.Fatal(err)
	}
	if _, e := Audit(t.Context(), p.Root, ""); e == nil {
		t.Fatal("accepted changed totals")
	}
	b.Items[0].Directory = filepath.Join(t.TempDir(), "001")
	b.Items[0].ReadBytes--
	if err := surface.SaveJSON(index, b); err != nil {
		t.Fatal(err)
	}
	if _, e := Audit(t.Context(), p.Root, ""); e == nil {
		t.Fatal("accepted external item")
	}
	if err := os.WriteFile(index, raw, 0600); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(p.Root, "001", "blocks.jsonl")
	old := mustRead(t, log)
	lines := bytes.Split(old, []byte{'\n'})
	lines[0], lines[1] = lines[1], lines[0]
	if err := os.WriteFile(log, bytes.Join(lines, []byte{'\n'}), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := Audit(t.Context(), p.Root, ""); e == nil {
		t.Fatal("accepted shuffled random log")
	}
	if err := os.WriteFile(log, old, 0600); err != nil {
		t.Fatal(err)
	}
	task := filepath.Join(p.Root, "task.json")
	var info TaskInfo
	if err := json.Unmarshal(mustRead(t, task), &info); err != nil {
		t.Fatal(err)
	}
	info.Updated = info.Updated.Add(time.Second)
	if err := surface.SaveJSON(task, info); err != nil {
		t.Fatal(err)
	}
	auditOK(t, p.Root, "")
	if _, e := Audit(t.Context(), p.Root, r.Digest); e == nil {
		t.Fatal("changed task accepted against external pin")
	}
	if err := os.Rename(log, log+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(log+".saved", log); err == nil {
		if _, e := Audit(t.Context(), p.Root, ""); e == nil {
			t.Fatal("accepted linked log")
		}
	}
}

func TestAuditContinuationLocalOnly(t *testing.T) {
	p := batchFixture(t)
	p.Opt.Passes = 2
	interruptBatch(t, p, 1, 2, "running")
	if _, err := Audit(t.Context(), p.Root, ""); err == nil {
		t.Fatal("accepted incomplete cancelled batch")
	}
	next := continueBatch(p)
	if _, err := Run(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.Root, p.Root+"-archived"); err != nil {
		t.Fatal(err)
	}
	r := auditOK(t, next.Root, "")
	if len(r.Warnings) < 2 {
		t.Fatal(r)
	}
	seed := filepath.Join(next.Root, ".previous", "002", "progress.json")
	if err := os.Remove(seed); err != nil {
		t.Fatal(err)
	}
	if _, err := Audit(t.Context(), next.Root, ""); err == nil {
		t.Fatal("missing seed accepted")
	}
}

func TestAuditDeepReplayFromCheckpoint(t *testing.T) {
	now := time.Now()
	seed := surface.Result{
		Schema: surface.Schema, ID: "demo", Source: "synthetic.img", Pass: 1, Started: now, Finished: now.Add(time.Second),
		Status: "cancelled", Error: "interrupted", Size: 8192, Planned: 8192, Read: 4096, Attempted: 4096, Blocks: 1, Sector: 512,
		Duration: time.Millisecond, Options: surface.Options{Mode: "deep", BlockBytes: 4096, Timeout: 2 * time.Second, MaxErrors: 2},
		Fingerprint: "synthetic", Bins: [5]int64{1}, Map: []int{0, -1},
		Segments: []surface.Segment{{Offset: 0, ReadBytes: 4096, Duration: time.Millisecond}},
	}
	entry := surface.Anomaly{Offset: 4096, ReadBytes: 4096, Requested: 4096, Latency: time.Second}
	r := seed
	r.Status, r.Error = "complete", ""
	r.Blocks, r.Read, r.Attempted = 2, 8192, 8192
	r.Duration += entry.Latency
	r.Segments = append(r.Segments, surface.Segment{Offset: 4096, ReadBytes: 4096, Duration: entry.Latency})
	r.Bins[4]++
	r.Map = []int{0, 4}
	r.Alerts = []surface.Anomaly{entry}
	r.Retests = []surface.Anomaly{entry}
	var log bytes.Buffer
	if err := json.NewEncoder(&log).Encode(entry); err != nil {
		t.Fatal(err)
	}
	verify := func() error {
		_, err := r.AuditLog(t.Context(), bytes.NewReader(log.Bytes()), &seed)
		return err
	}
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	r.Retests[0].Offset = 0
	if err := verify(); err == nil {
		t.Fatal("unrelated retest")
	}
	r.Retests[0] = entry
	r.Map[1] = 0
	if err := verify(); err == nil {
		t.Fatal("wrong map")
	}
	r.Map[1] = 4
	r.Bins[4], r.Bins[3] = 0, 1
	if err := verify(); err == nil {
		t.Fatal("changed latency bins")
	}
}

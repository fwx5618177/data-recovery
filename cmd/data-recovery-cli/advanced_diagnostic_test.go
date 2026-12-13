package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
)

func diagnosticOptions() surface.Options {
	return surface.Options{Mode: "full", Passes: 1, BlockBytes: 4096, MaxErrors: 3, Timeout: time.Second}
}

func TestMCPResumeBatch(t *testing.T) {
	s := mcpTestSession(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	plan := surfacebatch.Request{Prefix: "TEST", Root: filepath.Join(s.root, "old"), Paths: s.sources, Jobs: 1, Opt: diagnosticOptions(), Progress: func(i int, r *surface.Result) error {
		if i == 1 && r.Status == "running" {
			cancel()
		}
		return nil
	}}
	_, err := surfacebatch.Run(ctx, plan)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = os.Remove(s.sources[0]); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{
		`{"batch":"next","sources":[1,2]}`,
		`{"batch":"next","sources":[2,1],"resumeBatch":"old"}`,
		`{"batch":"next","sources":[1,2],"resumeBatch":"old","mode":"quick"}`,
		`{"batch":"next","sources":[1,2],"resumeBatch":"../old"}`,
		`{"batch":"next","sources":[1,2],"resumeBatch":"old","resume":"old/002/progress.json"}`,
	} {
		if _, err = s.call("surface_start", json.RawMessage(v)); err == nil {
			t.Fatalf("should refuse %s", v)
		}
	}
	s.startTask = func(args []string) (any, error) {
		req, e := parseBatch(false, args)
		if e != nil {
			return nil, e
		}
		return surfacebatch.Run(t.Context(), *req)
	}
	value, err := s.call("surface_start", json.RawMessage(`{"batch":"next","sources":[1,2],"resumeBatch":"old"}`))
	if err != nil {
		t.Fatal(err)
	}
	b := value.(*surfacebatch.Batch)
	if b.Status != "complete" || len(b.Items) != 2 || b.Items[0].Disposition != "reused" || b.Items[1].Disposition != "resumed" || !b.Items[1].FullRead {
		t.Fatal(b)
	}
}

func TestMCPExternalReport(t *testing.T) {
	s := mcpTestSession(t)
	if err := os.WriteFile(filepath.Join(s.root, "hd.txt"), []byte("HD Tune Pro: DEMO-Drive Error Scan\r\nSerial number : DISK0001\r\nScanned data : 3999 GB\r\nDamaged Blocks : 0.0 %\r\nElapsed Time : 7:46:17\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := s.call("surface_import", json.RawMessage(`{"batch":"external","files":["../hd.txt"]}`)); e == nil {
		t.Fatal("accepted nonlocal path")
	}
	if _, e := s.call("surface_import", json.RawMessage(`{"batch":"external","files":["hd.txt"]}`)); e != nil {
		t.Fatal(e)
	}
	if _, err := os.Stat(filepath.Join(s.root, "external", "index.json")); err != nil {
		t.Fatal(err)
	}
	if val, err := importCommand([]string{"--format", "invalid", "a.txt"}); val != nil || err == nil {
		t.Fatal("failed validation must not yield a typed nil")
	}
}

func TestCalibratePolicies(t *testing.T) {
	s := mcpTestSession(t)
	r := surface.Scan(t.Context(), "labelled", s.sources[0], diagnosticOptions(), surface.Hooks{})
	if !r.FullRead() {
		t.Fatal(r.Error)
	}
	// Model a serial-verified device only in the saved fixture.
	r.Source = "/dev/sda"
	r.IsDevice = true
	r.Fingerprint = "SN-A"
	r.Before = &disk.SmartHealth{Available: true, Healthy: true, Serial: r.Fingerprint, Attributes: []disk.SmartAttribute{{ID: 5}, {ID: 197}, {ID: 198}}}
	r.After = r.Before
	r.Bins = [5]int64{r.Blocks - 1, 0, 0, 0, 1}
	if err := surface.SaveJSON(filepath.Join(s.root, "result.json"), r); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.sources[0]); err != nil {
		t.Fatal(err)
	}
	write := func(file, content string) string {
		path := filepath.Join(s.root, file)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	csv := write("label.csv", "result,expected\nresult.json,C\n")
	policy := write("candidate.json", `{"reviewSlow":2}`)
	v, err := calibrate([]string{"--candidate", policy, csv})
	if err != nil {
		t.Fatal(err)
	}
	viaMCP, e := s.call("grade_calibrate", json.RawMessage(`{"labels":"label.csv","candidates":["candidate.json"]}`))
	if e != nil || viaMCP.(calibration).Scores[1].FalsePass != 1 {
		t.Fatal(e, viaMCP)
	}
	if _, e := s.call("grade_calibrate", json.RawMessage(`{"labels":"../label.csv"}`)); e == nil {
		t.Fatal("accepted nonlocal labels")
	}
	regraded, e := s.call("grade", json.RawMessage(`{"results":["result.json"],"policy":"candidate.json"}`))
	if e != nil || regraded.([]verdict)[0].Grade.Level != "B" {
		t.Fatal(e, regraded)
	}
	report := v.(calibration)
	if report.DistinctDevices != 1 || report.Samples != 1 || report.Scores[0].Matches != 1 || report.Scores[1].FalsePass != 1 || report.Scores[1].Matrix["C"]["B"] != 1 {
		t.Fatalf("%+v %+v", report.Scores[0], report.Scores[1])
	}
	for _, bad := range []string{"null", `{"reviewSlow":null}`, `{"reviewSlow":2,"ReviewSlow":1}`, `{"reviewSlow":99}`, `{"other":1}`} {
		if _, e := calibrate([]string{"--candidate", write("candidate.json", bad), csv}); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	for _, bad := range []string{"", "../result.json,A", "result.json,S", "result.json,A\nresult.json,B"} {
		if _, e := calibrate([]string{write("label.csv", "result,expected\n"+bad)}); e == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestGradeWeakIdentityOrMissingAggregate(t *testing.T) {
	r := &surface.Result{Source: "/dev/sda", IsDevice: true, Status: "complete", Read: 4096, Size: 4096, Planned: 4096}
	h := &disk.SmartHealth{Available: true, Healthy: true, Attributes: []disk.SmartAttribute{{ID: 5}, {ID: 197}, {ID: 198}}}
	r.Before, r.After = h, h
	for _, sn := range []string{"", "unknown", "N/A", "0-000", "FFFFFFFF", " not available ", "SN\x00"} {
		h.Serial = sn
		if r.Assess().Level != "UNKNOWN" {
			t.Fatalf("accepted %q", sn)
		}
	}
	h.Serial = "SN-A"
	if r.Assess().Level != "A" {
		t.Fatal(r.Assess())
	}
	h.Attributes[1].Raw = 1
	if r.Assess().Level != "D" {
		t.Fatal("ignored raw ATA error")
	}
	r.After = &disk.SmartHealth{Serial: "SN-B"}
	if r.Assess().Level != "UNKNOWN" {
		t.Fatal("conflicting identities")
	}
}

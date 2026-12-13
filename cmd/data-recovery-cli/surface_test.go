package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBatchAndOffline(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "image.bin")
	missing := filepath.Join(dir, "missing")
	if err := os.WriteFile(input, make([]byte, 1<<20+9), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "batch")
	args := []string{"--output", root, missing, input}
	b, err := runBatch(t.Context(), false, args)
	if err == nil || b == nil || len(b.Items) != 2 || b.Items[0].Status != "failed" || !b.Items[1].FullRead || b.Items[1].ReadBytes != 1<<20+9 {
		t.Fatal(b, err)
	}
	for _, f := range []string{"index.json", "001/result.json", "001/report.html", "002/progress.json", "002/result.json", "002/anomalies.jsonl", "002/report.html"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runBatch(t.Context(), false, args); err == nil {
		t.Fatal("overwrote an earlier run")
	}
	if err := os.Remove(input); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(root, "002", "result.json")
	second := filepath.Join(dir, "offline")
	b, err = runBatch(t.Context(), true, []string{"--output", second, raw})
	if err != nil || !b.Items[0].FullRead {
		t.Fatal(b, err)
	}
	before, e1 := os.ReadFile(filepath.Join(root, "002", "report.html"))
	after, e2 := os.ReadFile(filepath.Join(second, "001", "report.html"))
	if e1 != nil || e2 != nil || !bytes.Equal(before, after) {
		t.Fatal("offline report differs")
	}
	if _, err := runBatch(t.Context(), true, []string{"--output", filepath.Join(dir, "bad"), filepath.Join(root, "index.json")}); err == nil {
		t.Fatal("accepted unrelated JSON")
	}
}

func TestLimitedBatch(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input.img")
	if err := os.WriteFile(input, make([]byte, 12345), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := runBatch(t.Context(), false, []string{"--output", filepath.Join(root, "batch"), "--limit-bytes", "4100", input})
	if err != nil || b.Items[0].Status != "partial" || b.Items[0].FullRead || b.Items[0].ReadBytes != 4100 {
		t.Fatal(b, err)
	}
	for _, extra := range [][]string{{"--block-kib", "0", input}, {"--timeout", "0", input}, {input, input}, {input, "--pdf"}, {"--max-errors", "-2", input}} {
		bad := filepath.Join(root, "bad")
		if _, err := runBatch(t.Context(), false, append([]string{"--output", bad}, extra...)); err == nil {
			t.Fatal(extra)
		}
		if _, err := os.Stat(bad); !os.IsNotExist(err) {
			t.Fatal("created output on argument error")
		}
	}
}

func TestCancelledBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	root := t.TempDir()
	b, err := runBatch(ctx, false, []string{"--output", filepath.Join(root, "batch"), filepath.Join(root, "input.img")})
	if err == nil || b == nil || len(b.Items) > 0 {
		t.Fatal(b, err)
	}
}

func TestAtomicWriteFailurePreservesProgress(t *testing.T) {
	name := filepath.Join(t.TempDir(), "progress.json")
	if err := saveJSON(name, 1); err != nil {
		t.Fatal(err)
	}
	if err := saveJSON(name, make(chan int)); err == nil {
		t.Fatal("expected encode error")
	}
	data, err := os.ReadFile(name)
	if err != nil || !json.Valid(data) || string(data) != "1\n" {
		t.Fatal(err, string(data))
	}
}

func TestBatchStrictFlags(t *testing.T) {
	src := filepath.Join(t.TempDir(), "input")
	for _, args := range [][]string{{"--output", "--pdf", src}, {"--output", "test", "--pdf", "false", src}, {"--output", "d", "--mode", "bad", src}, {"--output", "d", "--passes", "2", "--passes", "5", src}, {"--output", "test", "--policy=", src}, {"--output", "d", "--serial", "sn", src}} {
		if _, err := parseBatch(false, args); err == nil {
			t.Fatal(args)
		}
	}
}

func TestOfflineCompareAndGrade(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "a.img")
	if err := os.WriteFile(src, make([]byte, 4097), 0600); err != nil {
		t.Fatal(err)
	}
	batch := filepath.Join(root, "result")
	if _, err := runBatch(t.Context(), false, []string{"--output", batch, "--passes", "2", src}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	files := []string{filepath.Join(batch, "001", "pass-01.json"), filepath.Join(batch, "001", "result.json")}
	got, err := gradeFiles(files, true)
	if err != nil || len(got.([]verdict)) != 2 || got.([]verdict)[1].Grade.Level != "UNKNOWN" {
		t.Fatal(got, err)
	}
	rule := filepath.Join(root, "rules.json")
	if err := os.WriteFile(rule, []byte(`{"reviewSlow":2,"failErrors":9}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = gradeFiles(append([]string{"--policy", rule}, files...), false)
	if err != nil || got.([]verdict)[0].Grade.Policy.FailErrors != 9 {
		t.Fatal(got, err)
	}
	if err := os.WriteFile(rule, []byte(`{"misprinted":4}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = gradeFiles(append([]string{"--policy", rule}, files...), false); err == nil {
		t.Fatal("accepted unknown policy")
	}
}

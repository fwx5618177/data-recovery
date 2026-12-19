package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestLocalCatalogAndApproval(t *testing.T) {
	for i, s := range localSpecs {
		if slices.Index(localNames, s.name) != i {
			t.Fatal("duplicate", s.name)
		}
		help, ok := commandHelp("local", []string{s.name, "--help"})
		if !ok || !strings.Contains(help, "local "+s.name) || strings.Contains(help, "--approve") != s.review {
			t.Fatal("help", s, help)
		}
		if _, err := s.parse([]string{"--method", "DeleteFile"}); err == nil {
			t.Fatal("arbitrary option", s)
		}
		if _, err := s.parse([]string{"--approve", "a", "--approve", "b"}); err == nil {
			t.Fatal("duplicate approval", s)
		}
	}
	for _, name := range filesNames {
		if _, ok := commandHelp("files", []string{name, "--help"}); !ok {
			t.Fatal(name)
		}
	}
	for _, args := range [][]string{
		{}, {"missing"}, {"system", "--approve", "x"}, {"system", "--"}, {"space"}, {"space", "--path", "--bad"}, {"duplicates", "--dir", "a", "--dir", "b"},
		{"bitlocker-scan", "--source", "test", "--password", "never-allowed"}, {"smb-scan", "--host", "a", "--user", "b"},
		{"backup-schedule", "--source", "x", "--output", "y", "--hour", "25"},
	} {
		if _, err := localCommand(args); err == nil {
			t.Fatal("unexpected dispatch", args)
		}
	}
	spec := localSpecs[slices.Index(localNames, "smb-scan")]
	p := localArgs{"host": "nas.invalid", "user": "unit", "share": "documents", "password-stdin": "true"}
	v, err := runLocal(t.Context(), spec, p, nil)
	if err != nil || v.(object)["status"] != "preview" {
		t.Fatal(v, err)
	}
	p["approve"] = v.(object)["approval"].(string)
	p["share"] = "different"
	if _, err = runLocal(t.Context(), spec, p, nil); err == nil {
		t.Fatal("accepted changed source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = runLocal(ctx, spec, p, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLocalReadOnlyAndSignedOutput(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "known.txt")
	hash := strings.Repeat("AB", 32)
	if err := os.WriteFile(db, []byte(hash+"\n"+strings.Repeat("!", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(args ...string) object {
		t.Helper()
		v, err := localCommand(args)
		if err != nil {
			t.Fatal(args, err)
		}
		return v.(object)
	}
	if call("system")["result"].(object)["platform"] != runtime.GOOS {
		t.Fatal("platform")
	}
	call("space", "--path", dir)
	if got := call("nsrl", "--database", db, "--sha256", hash)["result"].(object); got["entries"] != 1 || got["knownBenign"] != true {
		t.Fatal(got)
	}
	call("validate-output", "--source", db, "--output", filepath.Join(dir, "nested", "dest"))
	for _, v := range [][2]string{{dir, dir}, {db, db}, {filepath.Join(dir, "absent"), dir}, {db, filepath.Join(db, "child")}} {
		if _, err := localCommand([]string{"validate-output", "--source", v[0], "--output", v[1]}); err == nil {
			t.Fatal("unsafe target", v)
		}
	}
	if runtime.GOOS != "windows" {
		if _, err := localCommand([]string{"shadows"}); err == nil {
			t.Fatal("unsupported OS reported success")
		}
	}
	out := filepath.Join(dir, "new")
	preview := call("diagnostics", "--output", out)
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("preview wrote output")
	}
	if _, err := localCommand([]string{"diagnostics", "--output", out + "-changed", "--approve", preview["approval"].(string)}); err == nil {
		t.Fatal("accepted wrong directory")
	}
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := localCommand([]string{"diagnostics", "--output", out, "--approve", preview["approval"].(string)}); err == nil {
		t.Fatal("overwrote directory")
	}
}

func TestLocalParallelAndVirtualImages(t *testing.T) {
	dir := t.TempDir()
	inputs := []string{filepath.Join(dir, "unit-a.img"), filepath.Join(dir, "unit-b.img")}
	for _, name := range inputs {
		if err := os.WriteFile(name, make([]byte, 2<<20), 0600); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(inputs)
	out := filepath.Join(dir, "scans")
	args := []string{"parallel-scan", "--sources", string(raw), "--jobs", "2", "--mode", "deep", "--output", out}
	v, err := localCommand(args)
	if err != nil {
		t.Fatal(v, err)
	}
	for _, file := range []string{"scan-001.json", "scan-002.json"} {
		if _, err := filesCommand([]string{"report", "--report", filepath.Join(out, file)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := localCommand(args); err == nil {
		t.Fatal("replaced existing reports")
	}
	v, err = localCommand([]string{"raid-scan", "--level", "raid0", "--sources", string(raw), "--mode", "deep", "--stripe", "65536"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v)
	var result struct {
		Result struct {
			Scan struct {
				TotalScanned int64
				Duration     float64
			}
		}
	}
	if json.Unmarshal(data, &result) != nil || result.Result.Scan.Duration <= 0 {
		t.Fatalf("lost scan metrics: %.512s", data)
	}
}

func TestCaptureOptionsStrict(t *testing.T) {
	help, ok := commandHelp("surface-capture", []string{"--help"})
	if !ok || !strings.Contains(help, "surface-capture --list-windows\n") {
		t.Error("window discovery missing from capture help")
	}
	if runtime.GOOS != "windows" {
		if _, err := captureCommand([]string{"--list-windows"}); err == nil || !strings.Contains(err.Error(), "Windows") {
			t.Errorf("expected platform guidance for window discovery, got %v", err)
		}
	}
	if _, err := captureCommand([]string{"--list-windows", "--pdf"}); err == nil || !strings.Contains(err.Error(), "未知选项") {
		t.Errorf("window discovery must run alone, got %v", err)
	}
	args := []string{"--tool", "HDTune", "--pid", "42", "--output", "originals", "--import-output", "archive", "--pdf", "--log", "export.log", "--wait-log-seconds", "12"}
	r, approval, err := parseCapture(args)
	if err != nil || r.ProcessID != 42 || r.WaitLog != 12 || r.Count != 1 || r.Interval != 30 || !r.PDF || approval != "" {
		t.Fatal(r, approval, err)
	}
	for _, extra := range [][]string{{"--pid", "84"}, {"--pdf"}, {"--approve", ""}, {"--launch", "other.exe"}, {"--command", "anything"}} {
		if _, _, err := parseCapture(append(slices.Clone(args), extra...)); err == nil {
			t.Fatal(extra)
		}
	}
}

func TestLocalSurfaceReports(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "demo.img")
	if err := os.WriteFile(src, make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	batch := filepath.Join(dir, "surface-unit")
	if _, err := runBatch(t.Context(), false, []string{"--output", batch, src}); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "record.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 4))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	files, _ := json.Marshal([]string{img})
	v, err := localCommand([]string{"surface-illustrated", "--source", filepath.Join(batch, "001", "result.json"), "--dir", dir, "--screenshots", string(files)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(v.(object)["result"].(string), "report-with-screenshots.html"))
	if err != nil || !bytes.Contains(raw, []byte("data:image/png;base64,")) {
		t.Fatal("missing embedded screenshot", err)
	}
	v, err = localCommand([]string{"surface-history", "--dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	records, _ := json.Marshal(v.(object)["result"])
	if bytes.Count(records, []byte(`"resultPath"`)) != 2 {
		t.Fatalf("records: %s", records)
	}
	if _, err = localCommand([]string{"surface-locations"}); err != nil {
		t.Fatal(err)
	}
}

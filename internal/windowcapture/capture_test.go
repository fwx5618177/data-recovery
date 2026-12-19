package windowcapture

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBoundedWindowCommand(t *testing.T) {
	base := t.TempDir()
	r := Request{Tool: "Victoria", ProcessID: 43, Count: 3, Interval: 2, Output: filepath.Join(base, "raw (1)"), ImportOutput: filepath.Join(base, "report"), Log: filepath.Join(base, "new.log"), WaitLog: 30, FinalFrame: true, PDF: true}
	h := strings.Repeat("3", 64)
	args, e := r.arguments("", "cli", h)
	if e != nil || !slices.Contains(args, "-PreviewOnly") || slices.Contains(args, "-Approve") || !slices.Contains(args, "-FinalFrame") || !slices.Contains(args, "-WaitLogSeconds") || !slices.Contains(args, r.Output) {
		t.Fatal(args, e)
	}
	args, e = r.arguments(h, "cli", h)
	if e != nil || !slices.Contains(args, "-Approve") || slices.Contains(args, "-PreviewOnly") {
		t.Fatal(args, e)
	}
	for _, f := range []func(*Request){
		func(q *Request) { q.WaitLog = 0 }, func(q *Request) { q.Count = 64; q.Interval = 3600 }, func(q *Request) { q.Count = 65 }, func(q *Request) { q.ProcessID = 0 }, func(q *Request) { q.Interval = 0 }, func(q *Request) { q.ImportOutput = q.Output },
		func(q *Request) { q.Log = "" }, func(q *Request) { q.WaitLog = 1 }, func(q *Request) { q.Output = "relative" }, func(q *Request) { q.Tool = "other" },
	} {
		bad := r
		f(&bad)
		if _, err := bad.arguments("", "cli", h); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := r.arguments("bad", "cli", h); err == nil {
		t.Fatal("accepted approval")
	}
	response := fmt.Sprintf(`{"schema":"data-recovery.capture-operation/v1","status":"captured","action":"capture","approval":"%[1]s","plan":{},"result":{"count":3,"captureIndexSHA256":"%[1]s","import":{"indexSHA256":"%[1]s","receiptSHA256":"%[1]s","checkedFiles":10}}}`, h)
	if _, err := r.decode([]byte(response), h); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", strings.Repeat("a", 64)} {
		if _, err := r.decode([]byte(response), bad); err == nil {
			t.Fatal("accepted mismatched operation")
		}
	}
	r.Count++
	if _, err := r.decode([]byte(response), h); err == nil {
		t.Fatal("accepted missing frame")
	}
}

func TestLaunchIsSeparateAndPinned(t *testing.T) {
	r := Request{Tool: "HDTune", Launch: filepath.Join(t.TempDir(), "HDTune.exe")}
	if _, err := r.arguments("", "", ""); err == nil {
		t.Fatal("missing digest")
	}
	r.Expected = strings.Repeat("0", 64)
	args, err := r.arguments("", "", "")
	if err != nil || !slices.Contains(args, "-LaunchOnly") || slices.Contains(args, "-ImportCLI") {
		t.Fatal(args, err)
	}
	r.PDF = true
	if _, err := r.arguments("", "", ""); err == nil {
		t.Fatal("unexpected combined action")
	}
}

func TestCaptureDiscoveryIsBounded(t *testing.T) {
	w := `{"title":"Victoria - SSD","tool":"Victoria","processId":72,"startedUTC":"2026-12-01T00:00:00Z"}`
	if items, err := decodeWindows([]byte("[" + w + "]")); err != nil || len(items) != 1 || items[0].ProcessID != 72 {
		t.Fatal(items, err)
	}
	if items, err := decodeWindows([]byte("[]")); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	for _, raw := range []string{"null", "[" + w + "," + w + "]", "[" + strings.ReplaceAll(w, "Victoria", "Other") + "]", "[" + strings.ReplaceAll(w, "72", "0") + "]"} {
		if _, err := decodeWindows([]byte(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

package surface

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestErrorCommittedBeforeNextRead(t *testing.T) {
	opt := options()
	opt.Mode = "deep"
	r := Result{Options: opt, Planned: 8192}
	var got []int64
	err := r.measure(t.Context(), mock(func(b []byte, off int64) (int, error) {
		if off == 0 {
			return 0, io.ErrUnexpectedEOF
		}
		return len(b), nil
	}), Hooks{Progress: func(v *Result) error {
		if v.Errors > 0 {
			got = append(got, v.Attempted+int64(len(v.Retests)))
		}
		return nil
	}})
	if err == nil || len(got) != 2 || got[0] != 4096 || got[1] != 8193 {
		t.Fatal(err, got)
	}
}

func TestCrashBetweenErrorAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	r := Result{Pass: 2}
	cp := filepath.Join(dir, "progress.json")
	if r.VerifyInterruptedLog(cp) == nil {
		t.Fatal("missing log")
	}
	file := filepath.Join(dir, "pass-02-anomalies.jsonl")
	for _, body := range []string{"{", `{"requested":4096,"readBytes":128}`, `{"requested":4096,"readBytes":4096,"error":"read error"}`} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if r.VerifyInterruptedLog(cp) == nil {
			t.Fatal(body)
		}
	}
	if err := SaveJSON(file, Anomaly{Requested: 4096, ReadBytes: 4096}); err != nil {
		t.Fatal(err)
	}
	if err := r.VerifyInterruptedLog(cp); err != nil {
		t.Fatal(err)
	}
}

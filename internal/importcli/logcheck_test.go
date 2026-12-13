package importcli

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"data-recovery/internal/surfaceimport"
)

func TestLogCheckCoverageAndOriginalDigest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "single.log")
	for _, c := range []struct{ raw, want string }{
		{`{"tool":"Victoria","progress":0}`, "incomplete"},
		{`{"tool":"Victoria","progress":100,"lastLBA":98,"endLBA":99}`, "conflict"},
		{`{"tool":"Victoria","errors":3,"lastLBA":99,"endLBA":99}`, "reported-end"},
		{`{"tool":"Victoria","progress":100,"status":"interrupted"}`, "conflict"},
		{`{"tool":"Victoria","progress":100,"summary":{"status":"running"}}`, "conflict"},
		{`{"tool":"Victoria","errors":0,"model":"stopped"}`, "unknown"},
		{"HD Tune\nDamaged Blocks : 0.0 %\nElapsed Time : 0:10:00\n", "unknown"},
		{"Victoria\nErrors: 1\nDevice disconnected\n", "incomplete"},
		{"Victoria\nErrors: 1\nScan aborted by user!\n", "incomplete"},
		{"Victoria\nErrors: 1\nStatus: cancelled\n", "incomplete"},
		{"软件,序列号,读取错误,状态\nVictoria,S-001,0,扫描中\n", "incomplete"},
		{"LBA,Time(ms),Status\n0,3,OK\n10,0,failed\n", "unknown"},
	} {
		if err := os.WriteFile(path, []byte(c.raw), 0600); err != nil {
			t.Fatal(err)
		}
		v, err := LogCheck([]string{path})
		if err != nil {
			t.Fatal(c.raw, err)
		}
		got := v.(*surfaceimport.LogCheck)
		if got.Schema != "data-recovery.log-check/v1" || got.Status != "checked" || got.Coverage != c.want || got.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(c.raw))) {
			t.Fatalf("%q => %+v", c.raw, got)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected output", entries, err)
	}
}

func TestLogCheckFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "one.json")
	if err := os.WriteFile(path, []byte(`{"tool":"Victoria","progress":100}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {path, path}, {"--format", "hdtune", path}, {"--format", "victoria", "--format", "victoria", path}, {"--format", "other", path}, {"--output", path}, {"--format", "victoria"}, {filepath.Dir(path)}} {
		if _, err := LogCheck(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if err := os.Symlink(path, path+".link"); err == nil {
		if _, err := LogCheck([]string{path + ".link"}); err == nil {
			t.Fatal("accepted link")
		}
	}
	if err := os.WriteFile(path, []byte(`{"tool":"Victoria","progress":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LogCheck([]string{path}); err == nil {
		t.Fatal("accepted unfinished export")
	}
}

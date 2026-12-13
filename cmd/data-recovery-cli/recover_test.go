package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"data-recovery/internal/session"
)

// Use two separate test processes so no reader or filesystem cache can leak
// from scan into recover. The subprocess has no physical device arguments.
func TestStandaloneRecover(t *testing.T) {
	if os.Getenv("DR_TEST_CLI") == "1" {
		os.Args = append([]string{"data-recovery-cli"}, os.Args[3:]...)
		main()
		return
	}
	var content bytes.Buffer
	zw := zip.NewWriter(&content)
	w, err := zw.Create("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("test zip contents")); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	input := filepath.Join(root, "source.img")
	output := filepath.Join(root, "output")
	raw := make([]byte, 4<<20)
	copy(raw, content.Bytes())
	if err = os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cli := func(success bool, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestStandaloneRecover$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "DR_TEST_CLI=1")
		if log, err := cmd.CombinedOutput(); success != (err == nil) {
			t.Fatalf("%v: %v %s", args, err, log)
		}
	}
	path := filepath.Join(root, "scan.json")
	cli(true, "scan", input, "--mode", "deep", "--output", path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snap session.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil || len(snap.Files) != 1 || snap.SourceFingerprint == "" || snap.DrivePath != input {
		t.Fatalf("%+v %v", snap, err)
	}
	cli(true, "recover", path, "--output", output, "--filter", "*.zip")
	count := 0
	err = filepath.WalkDir(output, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filepath.Ext(path) != ".zip" {
			return nil
		}
		got, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, content.Bytes()) {
			t.Fatal("ZIP mismatch")
		}
		count++
		return nil
	})
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	raw[0] = 0
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cli(false, "recover", path, "--output", filepath.Join(root, "changed"))
	cli(false, "scan", input, "--output", input)
}

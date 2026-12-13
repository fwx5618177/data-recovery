package main

import (
	"os"
	"path/filepath"
	"testing"

	"data-recovery/internal/surfaceimport"
)

func TestVerifyImportCommand(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(source, []byte("HD Tune Pro: DEMO Error Scan\nDamaged Blocks: 0.0 %\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "import")
	for _, bad := range [][]string{{"--attach", "1=1"}, {"--attach", "3=2"}, {"--attach", "2=1", "--attach", "2=1"}} {
		args := append([]string{"--output", out}, bad...)
		if _, err := importCommand(append(args, source)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	b, err := importCommand([]string{"--output", out, source})
	if err != nil {
		t.Fatal(err)
	}
	digest := b.(*surfaceimport.Batch).IndexSHA256
	r, err := verifyImportCommand([]string{"--sha256", digest, out})
	if err != nil || !r.(*surfaceimport.Verification).Pinned {
		t.Fatal(err, r)
	}
	for _, bad := range [][]string{{"--sha256", "", out}, {"--sha256", digest, "--sha256", digest, out}, {out, out}, {source}} {
		if _, e := verifyImportCommand(bad); e == nil {
			t.Fatal("accepted", bad)
		}
	}
}

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

func TestEvidenceCommandsRequireUnchangedOutputsAndScope(t *testing.T) {
	t.Setenv("DATA_RECOVERY_TSA_URL", "")
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, t.TempDir())
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "restored.txt")
	buf := []byte("original")
	if err := os.WriteFile(p, buf, 0600); err != nil {
		t.Fatal(err)
	}
	rec := &recovery.FileRecoveryRecord{FileID: "f", State: recovery.RecoveryStateSuccess, OutputPath: p}
	file := &types.RecoveredFile{ID: "f", SHA256: fmt.Sprintf("%x", sha256.Sum256(buf))}
	manifest := func() string {
		t.Helper()
		path, err := recovery.ExportManifestJSON([]*recovery.FileRecoveryRecord{rec}, []*types.RecoveredFile{file}, dir)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := manifest()
	built, err := evidenceCommand("evidence", []string{path})
	if err != nil {
		t.Fatal(err)
	}
	out := built.(map[string]any)["directory"].(string)
	checked, err := evidenceCommand("evidence-verify", []string{out})
	if err != nil || checked.(map[string]any)["signatureVerified"] != true {
		t.Fatal(checked, err)
	}
	rec.OutputPath = filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(rec.OutputPath, buf, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := evidenceCommand("evidence", []string{manifest()}); err == nil {
		t.Fatal("accepted file outside root")
	}
	if err := os.WriteFile(p, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := evidenceCommand("evidence-verify", []string{out}); err == nil {
		t.Fatal("accepted altered file")
	}
	if _, err := evidenceCommand("evidence", []string{path}); err == nil {
		t.Fatal("signed altered file")
	}
	if _, err := evidenceCommand("evidence", []string{path, "--unknown"}); err == nil {
		t.Fatal("accepted unknown option")
	}
}

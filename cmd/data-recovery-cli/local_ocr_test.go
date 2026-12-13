package main

import (
	"os"
	"path/filepath"
	"testing"

	appcore "data-recovery/cmd/data-recovery"
)

func TestStrictLocalImageFailures(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "broken.jpg"), []byte("bad image"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, err := localOCRDirectory(t.Context(), dir, "report", nil); err == nil || result != nil {
		t.Fatal(result, err)
	}
	tools := appcore.NewLocalTools(t.Context())
	defer tools.Close()
	if matches, err := tools.FindDuplicateImages(dir, 5); err == nil || matches != nil {
		t.Fatal(matches, err)
	}
}

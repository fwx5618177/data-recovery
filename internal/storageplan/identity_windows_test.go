package storageplan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsFileIdentityByPathAndHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity.bin")
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	byPath, err := identity(path, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	byHandle, err := identity(path, nil, f)
	if err != nil || byPath == "" || byPath != byHandle {
		t.Fatalf("path identity %q, handle identity %q, error %v", byPath, byHandle, err)
	}
}

package disk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxDisksOverlap(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"sda/slaves", "sdb/slaves", "sda/sda1", "dm-0/slaves/sda1", "md0/slaves/dm-0"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "sda", "sda1", "partition"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sda", "sda1"), filepath.Join(root, "sda1")); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]bool{"/dev/sda": true, "/dev/sdb": false, "/dev/dm-0": true} {
		if same, err := linuxDisksOverlap(root, source, "/dev/md0"); err != nil || same != want {
			t.Errorf("source=%s overlap=%t err=%v", source, same, err)
		}
	}
	if _, err := linuxDisksOverlap(root, "/dev/missing", "/dev/sda"); err == nil {
		t.Fatal("missing sysfs entry accepted")
	}
}

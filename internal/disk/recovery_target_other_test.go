//go:build !windows

package disk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateOutputPathChecksExistingAncestor(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "destination")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if device, err := mountedDeviceForPath(resolved); err != nil || device == "" {
		t.Fatal("missing mount info", err)
	}
	device := "/dev/disk9999s1s1"
	validate := func(source, target string) error {
		return validateOutputPath(source, target, func(src, dir string) error {
			return validateUnixMount(src, dir, func(path string) (string, error) {
				if path != resolved {
					t.Fatalf("wrong mount lookup: %q", path)
				}
				if device == "" {
					return "", os.ErrNotExist
				}
				return device, nil
			})
		})
	}
	target := filepath.Join(link, "nested", "new")
	if err := validate("/dev/rdisk9999", target); err == nil || !strings.Contains(err.Error(), "同一块磁盘") {
		t.Fatalf("same disk not rejected: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("validation created destination: %v", err)
	}
	device = "server:/remote"
	if err := validate("/dev/rdisk9999", target); err != nil {
		t.Fatalf("network target: %v", err)
	}
	device = "unknown"
	if err := validate("/dev/rdisk9999", target); err == nil {
		t.Fatal("unknown local device accepted")
	}
	device = ""
	if err := validate("/dev/rdisk9999", target); err == nil {
		t.Fatal("mount lookup unavailable but output accepted")
	}
	if err := validate(filepath.Join(root, "test.img"), target); err != nil {
		t.Fatalf("image on local filesystem: %v", err)
	}
}

func TestNormalizeUnixDiskDevice(t *testing.T) {
	for in, want := range map[string]string{"/dev/disk3s5s1": "/dev/disk3", "/dev/rdisk123s12": "/dev/disk123", "/dev/sdb2": "/dev/sdb", "/dev/nvme0n1p10": "/dev/nvme0n1", "/dev/mmcblk1p2": "/dev/mmcblk1", "/dev/dm-0": "/dev/dm-0"} {
		if got := normalizeUnixDiskDevice(in); got != want {
			t.Errorf("%s normalized to %q, want %s", in, got, want)
		}
	}
}

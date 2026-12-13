//go:build !windows

package recovery

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/disk"
	"data-recovery/internal/testutil"
)

type reviewDevice struct {
	disk.DiskReader
	path string
}

func (d reviewDevice) DevicePath() string { return d.path }

// Read only the filesystem name for the temporary directory. Source data
// comes from memory. Do not rely on overriding a privileged command via PATH.
func TestReviewImageDestination(t *testing.T) {
	dir := t.TempDir()
	out, err := exec.CommandContext(t.Context(), "/bin/df", "-P", dir).Output()
	checkReview(t, err)
	_, line, ok := strings.Cut(string(out), "\n")
	fields := strings.Fields(line)
	if !ok || len(fields) == 0 {
		t.Fatalf("missing filesystem in %q", out)
	}
	device := fields[0]
	if !strings.HasPrefix(device, "/dev/") {
		if strings.HasPrefix(device, "//") || strings.Contains(device, ":/") {
			t.Skip("test requires a local temporary directory")
		}
		// Container overlays have no comparable block device. The same
		// preflight must reject an unknown local mapping.
		device = "/dev/disk9999999"
	}
	src := reviewDevice{testutil.NewMemReader(make([]byte, 8192)), device}
	if err := disk.ValidateRecoveryTarget(src.DevicePath(), dir); err == nil {
		t.Fatal("fixture must identify same disk")
	}
	dst := filepath.Join(dir, "clone.img")
	n, err := disk.DumpDiskToImage(context.Background(), src, dst, disk.DefaultImageOptions(), nil)
	if err == nil {
		t.Errorf("normal preflight rejected target, but image creation wrote %d bytes", n)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Error("unsafe target file was created")
	}
}

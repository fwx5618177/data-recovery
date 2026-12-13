//go:build !windows

package disk

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
)

func validateRecoveryTargetPlatform(sourceDevicePath string, outputDir string) error {
	if strings.TrimSpace(sourceDevicePath) == "" || strings.TrimSpace(outputDir) == "" {
		return nil
	}

	return validateUnixMount(sourceDevicePath, outputDir, mountedDeviceForPath)
}

func validateUnixMount(sourceDevicePath, outputDir string, lookup func(string) (string, error)) error {
	outputDevice, err := lookup(outputDir)
	if err != nil {
		return fmt.Errorf("无法确认恢复目录所在磁盘: %w", err)
	}

	if !strings.HasPrefix(outputDevice, "/dev/") {
		// Network storage has no local block mapping. Unknown local mounts must not silently pass.
		if strings.HasPrefix(outputDevice, "//") || strings.Contains(outputDevice, ":/") {
			return nil
		}
		return fmt.Errorf("无法确认输出目录的物理磁盘 (%s)", outputDevice)
	}

	// df may report a symlink such as /dev/mapper/vg-lv. Resolve it
	// before matching the kernel block-device names in sysfs.
	if resolved, err := filepath.EvalSymlinks(outputDevice); err == nil {
		outputDevice = resolved
	}
	sourceBase := normalizeUnixDiskDevice(sourceDevicePath)
	outputBase := normalizeUnixDiskDevice(outputDevice)
	same := sourceBase == outputBase
	if !same {
		var err error
		same, err = physicalDisksOverlap(sourceBase, outputBase)
		if err != nil {
			return fmt.Errorf("无法确认源盘与输出目录的物理磁盘关系: %w", err)
		}
	}
	if same {
		return fmt.Errorf(
			"恢复目录位于源盘所在的同一块磁盘（源盘 %s，恢复目录 %s），请改选另一块磁盘或外接盘",
			sourceDevicePath,
			filepath.Clean(outputDir),
		)
	}

	return nil
}

func normalizeUnixDiskDevice(path string) string {
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if cleanPath == "" {
		return ""
	}

	base := filepath.Base(cleanPath)
	if strings.HasPrefix(base, "rdisk") {
		base = base[1:]
	}
	switch {
	case strings.HasPrefix(base, "disk"):
		if idx := strings.Index(base[4:], "s"); idx >= 0 {
			base = base[:4+idx]
		}
	case strings.HasPrefix(base, "nvme"), strings.HasPrefix(base, "mmcblk"):
		if idx := strings.LastIndex(base, "p"); idx > 0 && isDigits(base[idx+1:]) {
			base = base[:idx]
		}
	case strings.HasPrefix(base, "sd"), strings.HasPrefix(base, "vd"), strings.HasPrefix(base, "xvd"):
		base = strings.TrimRightFunc(base, func(r rune) bool {
			return unicode.IsDigit(r)
		})
	}

	if base == "" {
		return ""
	}

	return filepath.Join("/dev", base)
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}

	for _, r := range value {
		if !unicode.IsDigit(r) {
			return false
		}
	}

	return true
}

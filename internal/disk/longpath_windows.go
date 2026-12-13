//go:build windows

package disk

import "path/filepath"

// Extended paths bypass normal Win32 resolution. Normalize absolute paths
// before applying a prefix and leave device names and relative paths alone.
func EnsureLongPath(p string) string {
	if len(p) < 240 || !filepath.IsAbs(p) || windowsDevicePrefix(p) {
		return p
	}
	return extendedWindowsPath(filepath.Clean(p))
}

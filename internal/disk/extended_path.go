package disk

import "strings"

func windowsDevicePrefix(path string) bool {
	return strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`)
}

// Input is a canonical Windows path. Keep prefix handling testable on all
// hosts, including the distinction between network and device namespaces.
func extendedWindowsPath(path string) string {
	if len(path) < 240 || windowsDevicePrefix(path) {
		return path
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC\` + path[2:]
	}
	if path[1:3] == `:\` {
		return `\\?\` + path
	}
	return path
}

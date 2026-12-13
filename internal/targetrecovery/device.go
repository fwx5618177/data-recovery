package targetrecovery

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Restrict the high-level recovery operation to disk and volume namespaces.
// A user-entered D: is ambiguous (a drive-relative working directory).
// The caller must choose an image or supply a canonical volume such as \\.\D:.
var (
	windowsDisk = regexp.MustCompile(`(?i)^\\\\(?:\.\\[a-z]:|[.?]\\physicaldrive[0-9]+|\?\\volume\{[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\})$`)
	macDisk     = regexp.MustCompile(`^/dev/r?disk[0-9]+(?:s[0-9]+)*$`)
)

func validateDevice(source string) error {
	switch runtime.GOOS {
	case "windows":
		if windowsDisk.MatchString(source) {
			return nil
		}
	case "darwin", "linux":
		if !strings.HasPrefix(source, "/dev/") || filepath.Clean(source) != source {
			break
		}
		resolved, err := filepath.EvalSymlinks(source)
		if err != nil || !strings.HasPrefix(resolved, "/dev/") {
			break
		}
		if runtime.GOOS == "darwin" && !macDisk.MatchString(resolved) {
			break
		}
		info, err := os.Stat(resolved)
		if err == nil && info.Mode()&os.ModeDevice != 0 && (runtime.GOOS == "darwin" || info.Mode()&os.ModeCharDevice == 0) {
			return nil
		}
	}
	return errors.New("请指定本机实际磁盘、卷设备或普通镜像文件")
}

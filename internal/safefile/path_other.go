//go:build !windows

package safefile

import (
	"runtime"
	"strings"
)

// ExpandLocalName normalizes platform aliases in a clean absolute path.
// Callers must still compare the result with filepath.EvalSymlinks.
func ExpandLocalName(abs string) (string, error) {
	// Accept only the macOS system aliases for /var and /tmp.
	if runtime.GOOS == "darwin" && (strings.HasPrefix(abs, "/var/") || strings.HasPrefix(abs, "/tmp/") || abs == "/tmp" || abs == "/var") {
		return "/private" + abs, nil
	}
	return abs, nil
}

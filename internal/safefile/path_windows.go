package safefile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// ExpandLocalName normalizes platform aliases in a clean absolute path.
// Callers must still compare the result with filepath.EvalSymlinks.
//
// EvalSymlinks also expands DOS short names, including ancestors such as
// RUNNER~1 in %TEMP%. GetLongPathName expands aliases independently of link
// resolution. Check every component first, including junctions and reparse
// points Go may not report as ModeSymlink.
func ExpandLocalName(abs string) (string, error) {
	vol := filepath.VolumeName(abs)
	if len(vol) != 2 || vol[1] != ':' || !filepath.IsAbs(abs) ||
		!(vol[0] >= 'a' && vol[0] <= 'z' || vol[0] >= 'A' && vol[0] <= 'Z') {
		return "", os.ErrInvalid
	}
	current := vol + `\`
	if abs == current {
		return abs, nil
	}
	for component := range strings.SplitSeq(abs[len(current):], `\`) {
		if !filepath.IsLocal(component) || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			return "", os.ErrInvalid
		}
		current = filepath.Join(current, component)
		st, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		attrs, ok := st.Sys().(*syscall.Win32FileAttributeData)
		if !ok || attrs.FileAttributes&blockedAttributes != 0 ||
			(!st.IsDir() && (current != abs || !st.Mode().IsRegular())) {
			return "", os.ErrInvalid
		}
	}

	p, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return "", err
	}
	var buf [windows.MAX_PATH]uint16
	name := buf[:]
	n, err := windows.GetLongPathName(p, &name[0], uint32(len(name)))
	if err != nil {
		return "", err
	}
	if n >= uint32(len(name)) && n <= 32768 {
		name = make([]uint16, n)
		n, err = windows.GetLongPathName(p, &name[0], n)
		if err != nil {
			return "", err
		}
	}
	if n == 0 || n >= uint32(len(name)) {
		return "", os.ErrInvalid
	}
	return windows.UTF16ToString(name[:n]), nil
}

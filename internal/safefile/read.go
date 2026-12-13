// Package safefile reads bounded local inputs, rejecting replacements and
// non-regular files before consuming potentially sensitive metadata.
package safefile

import (
	"io"
	"os"
	"strings"

	"data-recovery/internal/disk"
)

func Read(path string, limit int64) ([]byte, error) {
	if path == "" || disk.IsDevicePath(path) || strings.HasPrefix(strings.ReplaceAll(path, `\`, "/"), "//") {
		return nil, os.ErrInvalid
	}
	before, e := os.Lstat(path)
	if e != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > limit {
		return nil, os.ErrInvalid
	}
	f, e := OpenNoFollow(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	same := func(st os.FileInfo) bool {
		return st != nil && st.Mode().IsRegular() && st.Size() == before.Size() && st.ModTime().Equal(before.ModTime()) && os.SameFile(before, st)
	}
	if st, e := f.Stat(); e != nil || !same(st) {
		return nil, os.ErrInvalid
	}
	b, e := io.ReadAll(io.LimitReader(f, before.Size()+1))
	if e != nil || int64(len(b)) != before.Size() {
		return nil, os.ErrInvalid
	}
	if after, err := os.Lstat(path); err != nil || !same(after) {
		return nil, os.ErrInvalid
	}
	return b, nil
}

//go:build darwin || linux

package safefile

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Use openat directly: Root.OpenFile follows links that stay inside the
// root, and OpenRoot itself may block if a FIFO replaces the directory.
func OpenNoFollow(path string) (*os.File, error) {
	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOCTTY
	dir := filepath.Dir(path)
	parent, err := unix.Open(dir, flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(parent) }()
	fd, err := unix.Openat(parent, filepath.Base(path), flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

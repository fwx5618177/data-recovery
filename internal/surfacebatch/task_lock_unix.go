//go:build !windows

package surfacebatch

import (
	"os"

	"golang.org/x/sys/unix"
)

// O_NONBLOCK prevents a FIFO swapped in after Lstat from stalling a reader.
const recordReadFlags = unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOCTTY

// The caller closes the probe handle immediately if the lock was free.
func taskLockHeld(f *os.File) bool {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == unix.EWOULDBLOCK
}

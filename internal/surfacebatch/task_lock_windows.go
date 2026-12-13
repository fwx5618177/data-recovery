package surfacebatch

import (
	"os"

	"golang.org/x/sys/windows"
)

const recordReadFlags = os.O_RDONLY

// The caller closes the probe handle immediately if the lock was free.
func taskLockHeld(f *os.File) bool {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY|windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
	return err == windows.ERROR_LOCK_VIOLATION
}

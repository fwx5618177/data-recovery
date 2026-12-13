//go:build !windows

package updater

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

func trustedDirectory(path string, st os.FileInfo) bool {
	uid := os.Geteuid()
	for leaf := true; ; leaf = false {
		owner, ok := st.Sys().(*syscall.Stat_t)
		if !ok || int(owner.Uid) != uid && owner.Uid != 0 || !st.IsDir() {
			return false
		}
		// System-owned sticky directories such as /tmp may be ancestors,
		// but are not acceptable places to install or stage a program.
		if st.Mode().Perm()&0022 != 0 && (leaf || st.Mode()&os.ModeSticky == 0 || owner.Uid != 0) {
			// /Applications and its children may be writable by administrators.
			if runtime.GOOS != "darwin" || uid == 0 || owner.Uid != 0 || owner.Gid != 80 || st.Mode().Perm()&0002 != 0 {
				return false
			}
		}
		if filepath.Dir(path) == path {
			return true
		}
		path = filepath.Dir(path)
		var err error
		st, err = os.Lstat(path)
		if err != nil {
			return false
		}
	}
}

func protectedParent(path string) bool {
	_, err := secureDirectory(path)
	return err == nil
}

func acquireInstallLock(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func parentGone(pid int) bool { return os.Getppid() != pid }

// Never propagate set-id bits or group/other write access. Preserve the
// existing audience of a system install, including a shared macOS .app.
func permittedInstallation(path string) bool {
	st, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return permitsMode(st)
}

func permitsMode(st os.FileInfo) bool {
	owner, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(owner.Uid) == os.Geteuid() && st.Mode()&(os.ModeSetuid|os.ModeSetgid|0022) == 0
}

func setInstallPermissions(old imageStamp, stage string) error {
	mask := old.info.Mode().Perm() & 0055
	root, err := payloadDirectory(filepath.Dir(stage))
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), filepath.Base(stage), func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		return setEntryPermissions(root, path, mask)
	})
}

func setEntryPermissions(root *os.Root, path string, mask os.FileMode) error {
	before, e := root.Lstat(path)
	if e != nil || (!before.Mode().IsRegular() && !before.IsDir()) || !permitsMode(before) {
		return errUnsafePath
	}
	f, e := root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(st, before) || !permitsMode(st) || !st.IsDir() && (!st.Mode().IsRegular() || !payloadSingleLink(f)) {
		return errUnsafePath
	}
	if st.IsDir() || st.Mode().Perm()&0100 != 0 {
		return f.Chmod(0700 | mask)
	}
	return f.Chmod(0600 | (mask & 0044))
}

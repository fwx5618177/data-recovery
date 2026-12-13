package netfs

import (
	"strings"

	"golang.org/x/sys/unix"
)

func remoteMounts() []string {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || n < 1 {
		return nil
	}
	mounts := make([]unix.Statfs_t, n)
	n, err = unix.Getfsstat(mounts, unix.MNT_NOWAIT)
	if err != nil {
		return nil
	}
	var roots []string
	for _, m := range mounts[:min(len(mounts), n)] {
		path := unix.ByteSliceToString(m.Mntonname[:])
		if m.Flags&unix.MNT_LOCAL == 0 && strings.HasPrefix(path, "/Volumes/") && networkType(unix.ByteSliceToString(m.Fstypename[:])) {
			roots = append(roots, path)
		}
	}
	return roots
}

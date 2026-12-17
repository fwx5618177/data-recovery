package appcore

import (
	"strings"

	"golang.org/x/sys/unix"
)

func readOnlyMacVolume(exe string) bool {
	if !strings.HasPrefix(exe, "/Volumes/") {
		return false
	}
	var st unix.Statfs_t
	return unix.Statfs(exe, &st) != nil || st.Flags&unix.MNT_RDONLY != 0
}

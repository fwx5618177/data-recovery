//go:build !windows

package updater

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func downloadIdentity(f *os.File) (string, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", err
	}
	if st.Ino == 0 || st.Nlink != 1 || int(st.Uid) != os.Geteuid() || st.Mode&0022 != 0 {
		return "", errUnsafePath
	}
	return fmt.Sprintf("%x/%x/%x/%x", st.Dev, st.Ino, st.Ctim.Sec, st.Ctim.Nsec), nil
}

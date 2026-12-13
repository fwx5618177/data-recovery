//go:build !windows

package updater

import (
	"os"
	"syscall"
)

func payloadSingleLink(f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	data, ok := st.Sys().(*syscall.Stat_t)
	return ok && data.Nlink == 1
}

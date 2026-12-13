//go:build linux || darwin

package storageplan

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func dirID(f *os.File) (string, error) {
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() || st.Ino == 0 {
		return "", errors.New("无法核实目标父目录")
	}
	return fmt.Sprintf("%x/%x", st.Dev, st.Ino), nil
}

func setModified(f *os.File, ns int64) error {
	tv := unix.NsecToTimeval(ns)
	return unix.Futimes(int(f.Fd()), []unix.Timeval{tv, tv})
}

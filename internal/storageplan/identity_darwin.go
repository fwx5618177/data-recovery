package storageplan

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const readFlags = os.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK

func accessTime(info os.FileInfo) time.Time {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Atimespec.Unix())
	}
	return time.Time{}
}

func eligible(info, base os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	parent, known := base.Sys().(*syscall.Stat_t)
	return ok && known && st.Dev == parent.Dev && (info.IsDir() || info.Mode().IsRegular() && st.Nlink == 1) && st.Flags&unix.SF_DATALESS == 0
}

func identity(_ string, info os.FileInfo, _ *os.File) (string, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Ino == 0 {
		return "", errors.New("无法核对文件身份")
	}
	return fmt.Sprintf("%x/%x/%x/%x", st.Dev, st.Ino, st.Ctimespec.Sec, st.Ctimespec.Nsec), nil
}

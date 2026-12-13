//go:build !windows

package surfacebatch

import (
	"fmt"
	"os"
	"syscall"
)

func imageIdentity(_ string, fi os.FileInfo) string {
	stat, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return ""
	}
	return fmt.Sprintf("%x/%x", stat.Dev, stat.Ino)
}

func openedIdentity(_ *os.File, fi os.FileInfo) string {
	return imageIdentity("", fi)
}

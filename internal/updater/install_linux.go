package updater

import "golang.org/x/sys/unix"

func exchangeProgram(target, stage string) error {
	return unix.Renameat2(unix.AT_FDCWD, target, unix.AT_FDCWD, stage, unix.RENAME_EXCHANGE)
}

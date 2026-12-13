package updater

import "golang.org/x/sys/unix"

func exchangeProgram(target, stage string) error {
	return unix.RenamexNp(target, stage, unix.RENAME_SWAP)
}

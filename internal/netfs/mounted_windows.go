package netfs

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

func remoteMounts() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	return mappedDrives(mask, func(path string) bool {
		p, e := windows.UTF16PtrFromString(path)
		return e == nil && windows.GetDriveType(p) == windows.DRIVE_REMOTE
	})
}

// Do not trigger recall of offline or placeholder files just to offer them.
func ordinaryEntry(st os.FileInfo) bool {
	info, ok := st.Sys().(*syscall.Win32FileAttributeData)
	const blocked = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN
	return ok && info.FileAttributes&blocked == 0
}

package surfacebatch

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// Query metadata only, without touching image data or following a reparse
// point. The volume serial and file index survive a scheduler restart.
func imageIdentity(path string, _ os.FileInfo) string {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return handleIdentity(h)
}

func openedIdentity(f *os.File, _ os.FileInfo) string {
	return handleIdentity(windows.Handle(f.Fd()))
}

func handleIdentity(h windows.Handle) string {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileIndexHigh == 0 && info.FileIndexLow == 0 {
		return ""
	}
	return fmt.Sprintf("%x/%x/%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
}

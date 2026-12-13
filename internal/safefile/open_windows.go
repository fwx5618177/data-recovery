package safefile

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const blockedAttributes = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS

func OpenNoFollow(path string) (*os.File, error) {
	if parent, err := os.Lstat(filepath.Dir(path)); err != nil || !parent.IsDir() {
		return nil, os.ErrInvalid
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if typ, e := windows.GetFileType(h); e != nil || typ != windows.FILE_TYPE_DISK ||
		windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&blockedAttributes != 0 {
		_ = windows.CloseHandle(h)
		return nil, os.ErrInvalid
	}
	return os.NewFile(uintptr(h), path), nil
}

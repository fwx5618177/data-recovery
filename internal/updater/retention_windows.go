package updater

import (
	"encoding/binary"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func downloadIdentity(f *os.File) (string, error) {
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileIndexHigh|info.FileIndexLow == 0 || info.NumberOfLinks != 1 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", errUnsafePath
	}
	// FILE_BASIC_INFO starts with four LARGE_INTEGER timestamps.
	var basic struct {
		_    [0]uint64
		data [40]byte
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, &basic.data[0], uint32(len(basic.data))); err != nil {
		return "", err
	}
	changed := binary.LittleEndian.Uint64(basic.data[24:32])
	if changed == 0 {
		return "", errUnsafePath
	}
	return fmt.Sprintf("%x/%x/%x/%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, changed), nil
}

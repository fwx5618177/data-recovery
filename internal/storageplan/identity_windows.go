package storageplan

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const readFlags = os.O_RDONLY
const excludedAttrs = windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS

func accessTime(info os.FileInfo) time.Time {
	st, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return time.Time{}
	}
	// Exclude zero, sentinel and out-of-range FILETIMEs before conversion.
	ft := st.LastAccessTime
	const unixEpochTicks = 116444736000000000 // 100 ns ticks from 1601 to 1970
	ticks := uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
	if ticks <= unixEpochTicks || ticks > unixEpochTicks+math.MaxInt64/100 {
		return time.Time{}
	}
	return time.Unix(0, ft.Nanoseconds())
}

func eligible(info, _ os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && (info.IsDir() || info.Mode().IsRegular()) && st.FileAttributes&excludedAttrs == 0
}
func identity(path string, _ os.FileInfo, f *os.File) (string, error) {
	var h windows.Handle
	if f == nil {
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return "", err
		}
		h, err = windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return "", err
		}
		defer func() { _ = windows.CloseHandle(h) }()
	} else {
		h = windows.Handle(f.Fd())
	}
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return "", err
	}
	if st.FileIndexHigh|st.FileIndexLow == 0 || st.FileAttributes&excludedAttrs != 0 || st.NumberOfLinks != 1 {
		return "", errors.New("无法核对文件身份或存在硬链接")
	}
	// FILE_BASIC_INFO contains CreationTime, LastAccessTime, LastWriteTime
	// and ChangeTime (four little-endian int64s), followed by file attributes.
	var data [40]byte
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, &data[0], uint32(len(data))); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x/%x/%x/%x", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow, binary.LittleEndian.Uint64(data[24:32])), nil
}

func dirID(f *os.File) (string, error) {
	h := windows.Handle(f.Fd())
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &st); err != nil {
		return "", err
	}
	if st.FileIndexHigh|st.FileIndexLow == 0 || st.FileAttributes&excludedAttrs != 0 || st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", errors.New("无法核实目标父目录")
	}
	return fmt.Sprintf("%x/%x/%x", st.VolumeSerialNumber, st.FileIndexHigh, st.FileIndexLow), nil
}

func setModified(f *os.File, ns int64) error {
	ft := windows.NsecToFiletime(ns)
	return windows.SetFileTime(windows.Handle(f.Fd()), nil, &ft, &ft)
}

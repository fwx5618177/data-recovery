package disk

import (
	"errors"

	"golang.org/x/sys/unix"
)

// Statfs returns the APFS volume name directly. Avoid starting a subprocess
// for every output-path check, including paths containing whitespace.
func mountedDeviceForPath(path string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return "", err
	}
	device := unix.ByteSliceToString(st.Mntfromname[:])
	if device == "" {
		return "", errors.New("挂载设备名为空")
	}
	return device, nil
}

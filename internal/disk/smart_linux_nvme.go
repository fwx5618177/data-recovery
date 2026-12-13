//go:build linux

package disk

import (
	"os"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// Limit the native log read to an explicitly selected NVMe namespace.
// Namespace attribute "device" points at its own controller in sysfs.
var namespacePath = regexp.MustCompile(`^/dev/(nvme[0-9]+n[0-9]+)(?:p[0-9]+)?$`)

func queryLinuxNVMe(path string) *SmartHealth {
	match := namespacePath.FindStringSubmatch(path)
	if match == nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeDevice == 0 {
		return nil
	}
	// NVME_IOCTL_ADMIN_CMD from linux/nvme_ioctl.h, nvme_passthru_cmd is
	// 72 bytes on the supported Linux amd64 and arm64 targets. The only
	// operation issued is Get Log Page (SMART / Health, controller-wide).
	var log [512]byte
	cmd := linuxHealthCommand()
	var pin runtime.Pinner
	pin.Pin(&log[0])
	defer pin.Unpin()
	cmd.Address = uint64(uintptr(unsafe.Pointer(&log[0])))
	status, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), 0xc0484e41, uintptr(unsafe.Pointer(&cmd)))
	if errno != 0 || status != 0 {
		return nil
	}
	h := parseNVMeSmartHealthLog(log[:])
	if h == nil {
		return nil
	}
	read := func(key string) string {
		value, err := os.ReadFile("/sys/class/block/" + match[1] + "/device/" + key)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(value))
	}
	h.Model, h.Serial, h.Firmware = read("model"), read("serial"), read("firmware_rev")
	h.Source = "native-nvme"
	return h
}

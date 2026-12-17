//go:build !windows && !darwin

package disk

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"data-recovery/internal/types"
)

// listDrivesPlatform 非 Windows 平台的驱动器枚举实现
func listDrivesPlatform() ([]*types.DriveInfo, error) {
	switch runtime.GOOS {
	case "linux":
		return listDrivesLinux()
	default:
		return nil, fmt.Errorf("不支持的操作系统: %s", runtime.GOOS)
	}
}

// listDrivesLinux 从 /sys/block/ 获取 Linux 块设备列表
func listDrivesLinux() ([]*types.DriveInfo, error) {
	var drives []*types.DriveInfo

	// 读取 /sys/block/ 目录获取所有块设备
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil, fmt.Errorf("读取 /sys/block/ 失败: %w", err)
	}

	for _, entry := range entries {
		name := entry.Name()

		// 跳过 loop 设备和 ram 设备
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") {
			continue
		}

		devPath := "/dev/" + name
		sysPath := "/sys/block/" + name

		// 检查设备是否存在
		if _, err := os.Stat(devPath); err != nil {
			continue
		}

		// 读取磁盘大小（单位：512字节扇区）
		diskSize := getBlockDeviceSizeLinux(sysPath)

		// 判断是否可移动
		removable := isRemovableLinux(sysPath)

		// 判断设备类型名称
		devType := "physical"
		displayName := fmt.Sprintf("磁盘 %s", name)
		if strings.HasPrefix(name, "sd") {
			displayName = fmt.Sprintf("SCSI/SATA 磁盘 %s", name)
		} else if strings.HasPrefix(name, "nvme") {
			displayName = fmt.Sprintf("NVMe 磁盘 %s", name)
		} else if strings.HasPrefix(name, "vd") {
			displayName = fmt.Sprintf("虚拟磁盘 %s", name)
		} else if strings.HasPrefix(name, "mmcblk") {
			displayName = fmt.Sprintf("SD/eMMC 卡 %s", name)
			removable = true
		}

		drive := &types.DriveInfo{
			Path:        devPath,
			Name:        displayName,
			Size:        diskSize,
			SizeHuman:   types.FormatSize(diskSize),
			DriveType:   devType,
			FileSystem:  "",
			IsRemovable: removable,
		}

		drives = append(drives, drive)
	}

	return drives, nil
}

// getBlockDeviceSizeLinux 从 sysfs 读取块设备大小
func getBlockDeviceSizeLinux(sysPath string) int64 {
	sizePath := filepath.Join(sysPath, "size")
	data, err := os.ReadFile(sizePath)
	if err != nil {
		return 0
	}

	sectorCount, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}

	// /sys/block/xxx/size 的单位是 512 字节扇区
	return sectorCount * 512
}

// isRemovableLinux 从 sysfs 判断设备是否可移动
func isRemovableLinux(sysPath string) bool {
	removablePath := filepath.Join(sysPath, "removable")
	data, err := os.ReadFile(removablePath)
	if err != nil {
		return false
	}

	return strings.TrimSpace(string(data)) == "1"
}

//go:build darwin

package disk

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// macOS 原生 SMART：走 OS 自带的 `diskutil info` —— 不需要装 smartmontools。
// diskutil 输出里有 "SMART Status: Verified / Failing / Not Supported" 一项。

func querySmartNative(ctx context.Context, devicePath string) *SmartHealth {
	// devicePath 可能是 "/dev/disk0" 或 "disk0"。diskutil info 都能吃。
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(subCtx, "/usr/sbin/diskutil", "info", devicePath).CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil
	}
	h := parseDiskutilInfo(string(out))
	if h == nil {
		return nil
	}
	h.Source = "diskutil"

	// 全机 system_profiler 输出可能混入其他盘的序列号和计数，只采用当前设备的数据。
	return h
}

// parseDiskutilInfo 解 `diskutil info <device>` 的人类可读输出。
// 关键字段：
//
//	Device / Media Name:    Apple SSD AP1024Z
//	Device Identifier:      disk0
//	SMART Status:           Verified | Failing | Not Supported | Unknown
func parseDiskutilInfo(text string) *SmartHealth {
	h := &SmartHealth{Available: false}
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		key, val := splitDiskutilLine(l)
		switch {
		case key == "device / media name", key == "media name", key == "device / model":
			h.Model = val
		case key == "smart status":
			switch strings.ToLower(val) {
			case "verified":
				h.Available = true
				h.Healthy = true
			case "failing":
				h.Available = true
				h.Healthy = false
			case "not supported", "unknown", "":
				// USB 桥 / 虚拟盘常见 —— 不算可用
			}
		}
	}
	if !h.Available {
		return nil
	}
	return h
}

// splitDiskutilLine 把 "  Key: Value" 拆成 (lower(key), value)
func splitDiskutilLine(l string) (string, string) {
	idx := strings.Index(l, ":")
	if idx < 0 {
		return "", ""
	}
	return strings.ToLower(strings.TrimSpace(l[:idx])), strings.TrimSpace(l[idx+1:])
}

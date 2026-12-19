package disk

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// querySmartViaSmartctl 是 OS 原生路径都不通时的退路 —— 如果用户碰巧装了
// smartmontools 就用它。装不装由用户决定，主流程不依赖。
func querySmartViaSmartctl(ctx context.Context, devicePath string) *SmartHealth {
	bin := findSmartctl()
	if bin == "" {
		return nil // 没装就直接 nil，让 QuerySmart 知道 fallback 也没货
	}

	if runtime.GOOS == "windows" {
		if number, ok := windowsSmartctlName(devicePath); ok {
			devicePath = number
		}
	}
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Older smartctl builds may not implement JSON. Give both formats a
	// single budget so repeated failures do not double the preflight timeout.
	for _, format := range [][]string{{"-j"}, {}} {
		cmd := exec.CommandContext(subCtx, bin, append(format, "-H", "-A", "-i", devicePath)...)
		cmd.WaitDelay = time.Second
		data, err := cmd.Output()
		if subCtx.Err() != nil {
			return nil
		}
		if len(format) > 0 {
			if h := parseSmartJSON(data); h != nil && (h.Available || ValidSerial(h.Serial)) {
				return h
			}
			continue
		}
		if err != nil && len(data) == 0 {
			return &SmartHealth{Notes: fmt.Sprintf("smartctl 调用失败: %v", err)}
		}
		h := parseSmartctlOutput(string(data))
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() > 0 && cmd.ProcessState.ExitCode()&24 != 0 {
			h.Available, h.Healthy = true, false
		}
		return h
	}
	return nil
}

func windowsSmartctlName(path string) (string, bool) {
	raw, ok := strings.CutPrefix(strings.ToLower(path), `\\.\physicaldrive`)
	if !ok {
		return "", false
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || strconv.FormatUint(n, 10) != raw {
		return "", false
	}
	return "/dev/pd" + raw, true
}

// findSmartctl 找 smartctl 二进制路径
func findSmartctl() string {
	if p, err := exec.LookPath("smartctl"); err == nil {
		return p
	}
	candidates := []string{}
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/opt/homebrew/sbin/smartctl",
			"/opt/homebrew/bin/smartctl",
			"/usr/local/sbin/smartctl",
			"/usr/local/bin/smartctl",
		}
	case "linux":
		candidates = []string{"/usr/sbin/smartctl", "/sbin/smartctl"}
	case "windows":
		candidates = []string{
			`C:\Program Files\smartmontools\bin\smartctl.exe`,
			`C:\Program Files (x86)\smartmontools\bin\smartctl.exe`,
		}
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c); err == nil {
			return c
		}
	}
	return ""
}

// parseSmartctlOutput 解 smartctl -H -A -i 的人类可读输出。
// 用于不提供 JSON 的旧版本。
func parseSmartctlOutput(text string) *SmartHealth {
	h := &SmartHealth{}
	failed := false
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(l, "Device Model:") || strings.HasPrefix(l, "Model Number:"):
			h.Model = strings.TrimSpace(l[strings.Index(l, ":")+1:])
		case strings.HasPrefix(l, "Serial Number:") || strings.HasPrefix(l, "Serial:"):
			h.Serial = strings.TrimSpace(l[strings.Index(l, ":")+1:])
		case strings.HasPrefix(l, "Firmware Version:"):
			h.Firmware = strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
		case strings.HasPrefix(l, "SMART overall-health"), strings.HasPrefix(l, "SMART Health Status:"):
			_, status, _ := strings.Cut(l, ":")
			switch strings.ToUpper(strings.TrimSpace(status)) {
			case "PASSED", "OK":
				h.Available, h.Healthy = true, true
			case "FAILED", "BAD", "FAIL", "FAILED!":
				failed = true
			}
		case strings.HasPrefix(l, "Critical Warning:"):
			h.CriticalWarning = smartByte(l)
		case strings.HasPrefix(l, "Percentage Used:"):
			h.PercentageUsed = smartByte(l)
		case strings.HasPrefix(l, "Available Spare:"):
			h.AvailableSpare = smartByte(l)
		case strings.HasPrefix(l, "Available Spare Threshold:"):
			h.SpareThreshold = smartByte(l)
		case strings.HasPrefix(l, "Media and Data Integrity Errors:"):
			if n, ok := smartNumber(l, 64); ok {
				h.MediaErrors = &n
				h.UncorrectableErrors = n
			}
		case strings.HasPrefix(l, "Unsafe Shutdowns:"):
			h.UnsafeShutdowns = lastUintField(strings.ReplaceAll(l, ",", ""))
		case strings.HasPrefix(l, "Power On Hours:"):
			h.PowerOnHours = lastUintField(strings.ReplaceAll(l, ",", ""))
		case strings.HasPrefix(l, "Temperature:"), strings.HasPrefix(l, "Current Temperature:"):
			h.Temperature = int(lastUintField(l))
		default:
			// RAW_VALUE may end in annotations such as "(Min/Max 19/46)".
			fields := strings.Fields(l)
			if len(fields) < 10 || !strings.HasPrefix(fields[2], "0x") {
				continue
			}
			id, e1 := strconv.ParseUint(fields[0], 10, 8)
			current, e2 := strconv.ParseUint(fields[3], 10, 8)
			worst, e3 := strconv.ParseUint(fields[4], 10, 8)
			raw, e4 := strconv.ParseUint(fields[9], 10, 64)
			if id == 0 || e1 != nil || e2 != nil || e3 != nil || e4 != nil {
				continue
			}
			attr := SmartAttribute{ID: uint8(id), Name: fields[1], Current: uint8(current), Worst: uint8(worst), Raw: raw}
			if n, err := strconv.ParseUint(fields[5], 10, 8); err == nil {
				threshold := uint8(n)
				attr.Threshold = &threshold
			}
			h.addAttribute(attr)
		}
	}
	if failed || h.nvmeRisk() || h.PendingSectors > 0 || h.Reallocated > 0 || h.UncorrectableErrors > 0 {
		h.Available = true
		h.Healthy = false
	}
	return h
}

func lastUintField(line string) uint64 {
	fields := strings.Fields(line)
	for i := len(fields) - 1; i >= 0; i-- {
		f := strings.TrimRight(strings.TrimLeft(fields[i], "("), ")")
		if v, err := strconv.ParseUint(f, 10, 64); err == nil {
			return v
		}
	}
	return 0
}

func smartNumber(line string, bits int) (uint64, bool) {
	_, value, _ := strings.Cut(line, ":")
	fields := strings.Fields(strings.ReplaceAll(value, ",", ""))
	if len(fields) == 0 {
		return 0, false
	}
	v := strings.TrimSuffix(fields[0], "%")
	base := 10
	if strings.HasPrefix(v, "0x") {
		base = 0
	}
	n, err := strconv.ParseUint(v, base, bits)
	return n, err == nil
}

func smartByte(line string) *uint8 {
	n, ok := smartNumber(line, 8)
	if !ok {
		return nil
	}
	v := uint8(n)
	return &v
}

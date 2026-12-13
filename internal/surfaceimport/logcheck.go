package surfaceimport

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"data-recovery/internal/safefile"
)

// LogCheck describes the claims found in a single export. Even an explicitly
// reported endpoint is not a certificate of physical coverage or drive health.
type LogCheck struct {
	Schema   string `json:"schema"`
	Status   string `json:"status"`
	SHA256   string `json:"sha256"`
	Coverage string `json:"coverage"`
	External *Data  `json:"external"`
}

func CheckLog(path, format string) (*LogCheck, error) {
	raw, err := safefile.Read(path, maxInput)
	if err != nil || screenshotInput(raw, path) {
		return nil, errors.New("需要非空、未发生变化且不超过 16 MiB 的本地文本日志、CSV 或 JSON")
	}
	d, err := Parse(raw, format)
	if err != nil {
		return nil, err
	}
	return &LogCheck{Schema: "data-recovery.log-check/v1", Status: "checked", SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Coverage: d.coverage(), External: d}, nil
}

// Read only status words attached to summary fields or explicit event lines.
// File names, model names and individual failed block reads are not stop events.
var interruptedLine = regexp.MustCompile(`(?i)^(?:(?:disk )?(?:scan|test|operation|device|drive)\s+(?:was\s+|is\s+)?(?:abort(?:ed)?|cancel(?:ed|led)?|disconnect(?:ed)?|interrupt(?:ed)?|stopped|paused|not ready|removed)\b|(?:扫描|测试|设备|硬盘)(?:已)?(?:中止|中断|断开|移除|取消|停止|暂停))`)

func nonfinalStatus(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "running", "scanning", "in progress", "started", "partial", "incomplete", "aborted", "cancelled", "canceled", "interrupted", "disconnected", "stopped", "paused", "failed", "扫描中", "进行中", "未完成", "中止", "中断", "断开", "取消", "停止", "暂停":
		return true
	}
	return interruptedLine.MatchString(s)
}

func (d *Data) coverage() string {
	short := d.NonFinal
	reached := false
	if d.Progress != nil {
		short = short || *d.Progress < 100
		reached = *d.Progress == 100
	}
	if d.Last != nil && d.End != nil {
		short = short || *d.Last < *d.End
		reached = reached || *d.Last == *d.End
	}
	switch {
	case short && reached:
		return "conflict"
	case short:
		return "incomplete"
	case reached:
		return "reported-end"
	default:
		return "unknown"
	}
}

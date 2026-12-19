package disk

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"data-recovery/internal/logging"
)

// smartLogger 让 SMART 子系统在所有平台都能写诊断日志（Windows IOCTL 失败、
// macOS diskutil 输出、Linux ioctl 错误等）。不带 build tag，所有 _windows /
// _darwin / _linux 文件都能复用。
var smartLogger = logging.L().With("component", "smart")

// SMART 是磁盘的 Self-Monitoring, Analysis and Reporting Technology —— 现代盘自带
// 健康状态汇报。我们用它在用户开始扫描前，告诉他"这盘是不是要崩了"，避免在垂死的
// 盘上跑几小时扫描结果中途死掉。
//
// **v2.8.2 重构**：之前只调用本机 smartctl，没装就报"smartctl 未安装"白底框。
// 现在三平台都做原生集成，零外部依赖：
//
//   - Linux:   HDIO_DRIVE_CMD ioctl 直接拿 ATA SMART 512 字节数据
//   - Windows: IOCTL_STORAGE_PREDICT_FAILURE + IOCTL_ATA_PASS_THROUGH
//   - macOS:   `diskutil info -plist`
//             （都是 OS 自带，不需要装东西）
//
// 找不到原生路径时退化到 smartctl —— 但用户不会再因为没装 smartctl 就完全看不到健康。

// SmartAttribute preserves the normalized values and the original ATA number.
// A nil threshold means the device or driver did not supply it.
type SmartAttribute struct {
	ID        uint8  `json:"id"`
	Name      string `json:"name,omitempty"`
	Current   uint8  `json:"current"`
	Worst     uint8  `json:"worst"`
	Threshold *uint8 `json:"threshold,omitempty"`
	Raw       uint64 `json:"raw"`
}

func IsDevicePath(path string) bool { return looksLikeDevicePath(path) }

// SmartHealth 是用户视角的健康摘要，避免暴露原始 SMART 属性 ID（用户看不懂）。
type SmartHealth struct {
	DeviceID        string  `json:"deviceId,omitempty"`
	CriticalWarning *uint8  `json:"criticalWarning,omitempty"`
	PercentageUsed  *uint8  `json:"percentageUsed,omitempty"`
	AvailableSpare  *uint8  `json:"availableSpare,omitempty"`
	SpareThreshold  *uint8  `json:"spareThreshold,omitempty"`
	MediaErrors     *uint64 `json:"mediaErrors,omitempty"`

	UnsafeShutdowns     uint64           `json:"unsafeShutdowns,omitempty"`
	Firmware            string           `json:"firmware,omitempty"`
	Attributes          []SmartAttribute `json:"attributes,omitempty"`
	Available           bool             `json:"available"` // 数据是否成功拿到
	Healthy             bool             `json:"healthy"`   // 总体 PASS / FAIL
	Model               string           `json:"model"`
	Serial              string           `json:"serial"`
	PowerOnHours        uint64           `json:"powerOnHours"`        // 累计通电小时数
	Reallocated         uint64           `json:"reallocated"`         // 已重映射坏扇区数
	PendingSectors      uint64           `json:"pendingSectors"`      // 等待重映射的"摇摆扇区"
	UncorrectableErrors uint64           `json:"uncorrectableErrors"` // 不可纠正错误次数
	Temperature         int              `json:"temperature"`         // °C
	Notes               string           `json:"notes"`               // 给用户友好的话
	Source              string           `json:"source"`              // "native" / "smartctl" / "diskutil" / "unavailable"
}

// ValidSerial rejects common bridge placeholders. A match is still required
// against the operator-supplied identifier when one is provided.
func ValidSerial(s string) bool {
	if strings.TrimSpace(s) != s || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	id := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, s)
	switch id {
	case "", "NA", "UNKNOWN", "NULL", "NONE", "NOTAVAILABLE", "UNSPECIFIED", "DEFAULTSTRING", "TOBEFILLEDBYOEM", "NOSERIAL", "NOSERIALNUMBER":
		return false
	}
	return strings.Trim(id, "0") != "" && (len(id) < 4 || strings.Trim(id, "F") != "")
}

// HasCriticalIssue 任意一项不可恢复错误存在就返回 true，UI 应弹"立刻 ddrescue 镜像"警告
func (h *SmartHealth) HasCriticalIssue() bool {
	if !h.Available {
		return false
	}
	// Older offline reports may only retain the raw ATA table.
	for _, a := range h.Attributes {
		if (a.ID == 5 || a.ID == 197 || a.ID == 198) && a.Raw != 0 {
			return true
		}
	}
	return !h.Healthy || h.nvmeRisk() ||
		h.Reallocated > 0 ||
		h.PendingSectors > 0 ||
		h.UncorrectableErrors > 0
}

func (h *SmartHealth) nvmeRisk() bool {
	return h.CriticalWarning != nil && *h.CriticalWarning != 0 ||
		h.PercentageUsed != nil && *h.PercentageUsed >= 100 ||
		h.MediaErrors != nil && *h.MediaErrors > 0 ||
		h.AvailableSpare != nil && h.SpareThreshold != nil && *h.AvailableSpare < *h.SpareThreshold
}

// Keep the driver's explicit warning even when the bridge strips the ATA table.
func predictedHealth(data []byte, failure bool) *SmartHealth {
	h := parseATASmartData(data)
	if failure {
		h.Available, h.Healthy = true, false
	}
	return h
}

// QuerySmart 是对外唯一入口。先尝试 OS 原生路径，失败再退化到 smartctl，
// 都失败时返回 Available=false + Notes 解释为什么。永远不抛错（除非 path 空）。
//
// v2.8.40: 原生路径返回 Available=false + Notes 非空 时，**优先保留这条
// 具体提示**（而不是用泛泛的 unavailableHint）。NVMe 探到但 IOCTL 被拦截
// 这种情况，用户能直接看到"NVMe SSD，但是被驱动拦截 → 试管理员权限"等
// 可行动指引，比泛泛的"硬件限制"有用得多。
func QuerySmart(ctx context.Context, devicePath string) (*SmartHealth, error) {
	if devicePath == "" {
		return nil, fmt.Errorf("devicePath 为空")
	}
	smartLogger.Debug("QuerySmart 启动", "devicePath", devicePath)

	// 1. OS 原生（platform-specific 文件实现的 querySmartNative）
	devicePath = ResolveToPhysicalDriveWindows(devicePath)
	nativeResult := querySmartNative(ctx, devicePath)
	if nativeResult != nil && nativeResult.Available {
		writeNotes(nativeResult)
		smartLogger.Debug("QuerySmart 成功（原生路径）",
			"source", nativeResult.Source, "healthy", nativeResult.Healthy)
		return nativeResult, nil
	}

	// 2. smartctl 退路（如果用户碰巧装了）
	if nativeResult != nil && (nativeResult.Source == "identity-conflict" || nativeResult.Source == "volume-unresolved") {
		return nativeResult, nil
	}
	if h := querySmartViaSmartctl(ctx, devicePath); h != nil && (h.Available || ValidSerial(h.Serial)) {
		h.Source = "smartctl"
		if nativeResult != nil {
			h = combineSmart(h, nativeResult)
		}
		if h.Available {
			writeNotes(h)
		} else if h.Notes == "" {
			h.Notes = "已读取设备标识，未获取 SMART 健康数据。"
		}
		return h, nil
	}

	// 3. 都不行 —— 优先用原生路径给的具体 Notes，否则才走泛 hint
	if nativeResult != nil && nativeResult.Notes != "" {
		smartLogger.Info("QuerySmart 失败 但有具体 Notes",
			"source", nativeResult.Source, "notes", nativeResult.Notes)
		return nativeResult, nil
	}
	smartLogger.Info("QuerySmart 全部路径失败 → 返回泛 hint",
		"devicePath", devicePath)
	return &SmartHealth{
		Available: false,
		Source:    "unavailable",
		Notes:     unavailableHint(),
	}, nil
}

// QueryDetailedSmart supplements the requested device only. Keep the fast
// QuerySmart path for GUI preflight and avoid overriding a native warning.
func QueryDetailedSmart(ctx context.Context, path string) (*SmartHealth, error) {
	path = ResolveToPhysicalDriveWindows(path)
	h, err := QuerySmart(ctx, path)
	if err != nil || !h.Available || h.Source == "smartctl" || h.Source == "native-nvme" && ValidSerial(h.Serial) {
		return h, err
	}
	return combineSmart(h, querySmartViaSmartctl(ctx, path)), nil
}

func combineSmart(h, extra *SmartHealth) *SmartHealth {
	if extra == nil || h.Source == "identity-conflict" {
		return h
	}
	if extra.Source == "identity-conflict" || h.DeviceID != "" && extra.DeviceID != "" && h.DeviceID != extra.DeviceID ||
		ValidSerial(h.Serial) && ValidSerial(extra.Serial) && h.Serial != extra.Serial {
		return &SmartHealth{Source: "identity-conflict", Notes: "两种查询得到不同的序列号，无法确认设备身份"}
	}
	if !ValidSerial(h.Serial) && ValidSerial(extra.Serial) {
		h.Serial = extra.Serial
	}
	if h.Model == "" {
		h.Model = extra.Model
	}
	if h.Firmware == "" {
		h.Firmware = extra.Firmware
	}
	if h.DeviceID == "" {
		h.DeviceID = extra.DeviceID
	}
	if !extra.Available {
		return h
	}
	if extra.HasCriticalIssue() {
		h.Healthy = false
	}
	if h.PercentageUsed == nil {
		h.PercentageUsed = extra.PercentageUsed
	}
	if h.CriticalWarning == nil {
		h.CriticalWarning = extra.CriticalWarning
	}
	if h.MediaErrors == nil {
		h.MediaErrors = extra.MediaErrors
	}
	if h.AvailableSpare == nil {
		h.AvailableSpare = extra.AvailableSpare
	}
	if h.SpareThreshold == nil {
		h.SpareThreshold = extra.SpareThreshold
	}
	h.UnsafeShutdowns = max(h.UnsafeShutdowns, extra.UnsafeShutdowns)
	h.PowerOnHours = max(h.PowerOnHours, extra.PowerOnHours)
	h.Temperature = max(h.Temperature, extra.Temperature)
	for _, b := range extra.Attributes {
		found := false
		for i, a := range h.Attributes {
			if a.ID != b.ID {
				continue
			}
			found = true
			if b.Threshold != nil {
				h.Attributes[i].Threshold = b.Threshold
			}
			if b.Name != "" {
				h.Attributes[i].Name = b.Name
			}
			// Never hide a nonzero counter or an increase supplied by either query.
			switch a.ID {
			case 5, 197, 198, 199:
				h.Attributes[i].Raw = max(a.Raw, b.Raw)
			}
			break
		}
		if !found {
			h.Attributes = append(h.Attributes, b)
		}
	}
	h.Reallocated = max(h.Reallocated, extra.Reallocated)
	h.PendingSectors = max(h.PendingSectors, extra.PendingSectors)
	h.UncorrectableErrors = max(h.UncorrectableErrors, extra.UncorrectableErrors)
	h.Source += "+smartctl"
	writeNotes(h)
	return h
}

// writeNotes 把 SmartHealth 各项数据合成一句给用户看的话。
// 各 OS 实现都调它，保证文案一致。
func writeNotes(h *SmartHealth) {
	if h == nil || !h.Available {
		return
	}
	switch {
	case !h.Healthy:
		h.Notes = "SMART 报告失败状态或介质属性出现异常。请优先保护数据，建议先做镜像。"
	case h.Reallocated > 100 || h.PendingSectors > 50:
		h.Notes = fmt.Sprintf("已重映射 %d 个坏扇区 + %d 个摇摆扇区。建议先做镜像。",
			h.Reallocated, h.PendingSectors)
	case h.UncorrectableErrors > 0:
		h.Notes = fmt.Sprintf("发现 %d 次不可纠正错误。建议先做镜像。", h.UncorrectableErrors)
	case h.PendingSectors > 0 || h.Reallocated > 0:
		h.Notes = "发现重映射或待映射扇区，请先保护数据。"
	case h.PowerOnHours > 50000:
		h.Notes = fmt.Sprintf("通电时间 %d 小时（约 %d 年）。请结合设备型号、工作负载和错误记录评估。",
			h.PowerOnHours, h.PowerOnHours/24/365)
	case h.Temperature > 60:
		h.Notes = fmt.Sprintf("当前温度 %d°C 偏高，长时间扫描风险大。", h.Temperature)
	default:
		h.Notes = "已获取的 SMART 指标检查通过。未获取的项目无法判断。"
	}
}

// parseATASmartData 解析标准 ATA SMART READ DATA 返回的 512 字节数据。
//
// 结构（ATA8-ACS spec）：
//
//	offset 0-1: SMART revision number
//	offset 2-361: 30 个 vendor attribute（每个 12 字节）
//	  byte 0: attribute ID
//	  byte 1-2: status flags
//	  byte 3: current value (1-253，通常 100/200 起算)
//	  byte 4: worst value
//	  byte 5-10: raw value (6 字节小端，意义因 ID 而异)
//	  byte 11: reserved
//
// 本函数只挑用户最关心的几个 ID 出来。Linux / Windows 拿到 512 字节后都调这个。
func parseATASmartData(data []byte) *SmartHealth {
	if len(data) < 362 {
		return &SmartHealth{Available: false}
	}
	h := &SmartHealth{Available: true, Healthy: true}
	for i := 0; i < 30; i++ {
		off := 2 + i*12
		if off+12 > len(data) {
			break
		}
		id := data[off]
		if id == 0 {
			continue // 空 slot
		}
		// raw value 是 6 字节小端
		raw := uint64(data[off+5]) |
			uint64(data[off+6])<<8 |
			uint64(data[off+7])<<16 |
			uint64(data[off+8])<<24 |
			uint64(data[off+9])<<32 |
			uint64(data[off+10])<<40
		h.addAttribute(SmartAttribute{ID: id, Current: data[off+3], Worst: data[off+4], Raw: raw})
	}
	if len(h.Attributes) == 0 {
		return &SmartHealth{}
	}
	// 没有 SMART RETURN STATUS 时从属性反推 health：任何"重映射 / 摇摆 / 不可纠错" > 0 即不健康
	if h.Reallocated > 0 || h.PendingSectors > 0 || h.UncorrectableErrors > 0 {
		h.Healthy = false
	}
	return h
}

func (h *SmartHealth) addAttribute(attr SmartAttribute) {
	h.Attributes = append(h.Attributes, attr)
	id, raw := attr.ID, attr.Raw
	switch id {
	case 5: // Reallocated_Sector_Ct
		h.Reallocated = raw
	case 9: // Power_On_Hours —— 取低 32 位（高位常是噪声 / vendor flag）
		h.PowerOnHours = raw & 0xFFFFFFFF
	case 194: // Temperature_Celsius —— 低字节是当前温度
		t := int(raw & 0xFF)
		if t > 0 && t < 200 {
			h.Temperature = t
		}
	case 197: // Current_Pending_Sector
		h.PendingSectors = raw
	case 198: // Offline_Uncorrectable
		h.UncorrectableErrors = raw
	}
}

// unavailableHint 返回"SMART 不可用"时给用户的解释。各平台不同：
//   - macOS：可能是 USB 桥不透传 SMART
//   - Linux：可能是 USB 设备 / nvme / 没有 root
//   - Windows：可能是没有管理员 / 虚拟盘 / USB 桥
func unavailableHint() string {
	return "无法读取 SMART —— 多见于 U 盘 / SD 卡（USB 桥不透传 SMART 命令），" +
		"以及虚拟盘、镜像文件、网络盘。无法据此判断介质健康状况。"
}

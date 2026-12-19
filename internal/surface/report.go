package surface

import (
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"strconv"
	"time"

	"data-recovery/internal/disk"
)

//go:embed report.html
var markup string

var ataLabels = map[uint8]string{5: "重映射扇区", 9: "通电小时", 12: "通电次数", 193: "磁头加载次数", 194: "温度", 196: "重映射事件", 197: "待映射扇区", 198: "离线不可校正", 199: "接口 CRC 错误"}

var report = template.Must(template.New("report").Funcs(template.FuncMap{
	"percent": func(n, total int64) string {
		if total <= 0 {
			return "—"
		}
		pct := 100 * float64(n) / float64(total)
		if n < total && pct >= 99.9995 {
			return ">99.999%"
		}
		if n > 0 && pct < 0.0005 {
			return "<0.001%"
		}
		return fmt.Sprintf("%.3f%%", pct)
	},
	"display": func(v string) string {
		if v == "" {
			return "未获取"
		}
		return v
	},
	"metric": smartMetric,
	// Render the timestamps persisted in result.json. The process-local
	// monotonic clock cannot be reconstructed by an offline audit.
	"duration": func(a, b time.Time) string { return b.Round(0).Sub(a.Round(0)).Round(time.Millisecond).String() },
	"date":     func(t time.Time) string { return t.Format("2006-01-02 15:04:05 -07:00") },
	"decimal":  func(v float64) string { return fmt.Sprintf("%.2f", v) },
	"label": func(i int) string {
		return [...]string{"< 25 ms", "25 – <100 ms", "100 – <250 ms", "250 – <1000 ms", "≥ 1 s"}[i]
	},
	"attrName": func(a disk.SmartAttribute) string {
		if a.Name != "" {
			return a.Name
		}
		if name, ok := ataLabels[a.ID]; ok {
			return name
		}
		return "厂商属性"
	},
}).Parse(markup))

// Attribute absence must not be presented as an observed raw zero.
func smartMetric(h *disk.SmartHealth, id int) string {
	if h == nil || !h.Available {
		return "—"
	}
	if id == 194 && h.Temperature > 0 {
		return fmt.Sprintf("%d °C", h.Temperature)
	}
	if id == 9 && (h.PowerOnHours > 0 || h.Source == "native-nvme") {
		return strconv.FormatUint(h.PowerOnHours, 10)
	}
	if id == 198 && h.MediaErrors != nil {
		return strconv.FormatUint(*h.MediaErrors, 10)
	}
	if id == 198 && (h.UncorrectableErrors > 0 || h.Source == "native-nvme") {
		return strconv.FormatUint(h.UncorrectableErrors, 10)
	}
	for _, a := range h.Attributes {
		if int(a.ID) != id {
			continue
		}
		switch id {
		case 194:
			return "—"
		case 9:
			return strconv.FormatUint(h.PowerOnHours, 10)
		}
		return strconv.FormatUint(a.Raw, 10)
	}
	return "—"
}

func (r *Result) Validate() error {
	invalid := errors.New("无效或不一致的 surface/v1 读测数据")
	if r.Schema != Schema || r.ID == "" || r.Source == "" || r.Options.Validate() != nil || len(r.Segments) > 48 ||
		r.Read < 0 || r.Read > r.Attempted || r.Attempted > r.Planned || r.Planned > r.Size || r.Duration < 0 || r.Errors < 0 ||
		r.Started.IsZero() || r.Finished.IsZero() || r.Finished.Before(r.Started) {
		return invalid
	}
	planned := r.Options.planned(r.Size)
	if len(r.Map) > 512 || len(r.Alerts) > 64 || len(r.Retests) > 512 || len(r.History) > 5 || r.Pass < 0 || r.Pass > max(1, r.Options.Passes) {
		return invalid
	}
	if len(r.Map) > 0 && (planned <= 0 || int64(len(r.Map)) != min(512, 1+(planned-1)/r.Options.BlockBytes)) {
		return invalid
	}
	for _, k := range r.Map {
		if k < -1 || k > 5 {
			return invalid
		}
	}
	for _, group := range [][]Anomaly{r.Alerts, r.Retests} {
		for _, a := range group {
			if a.Offset < 0 || a.Requested <= 0 || a.Requested > r.Options.BlockBytes || a.Offset > planned-a.Requested || a.ReadBytes < 0 || a.ReadBytes > a.Requested || a.Latency < 0 {
				return invalid
			}
			if r.IsDevice && (r.Sector <= 0 || a.Offset%int64(r.Sector) != 0 || a.Requested%int64(r.Sector) != 0) {
				return invalid
			}
		}
	}
	if r.Planned != planned || r.IsDevice != disk.IsDevicePath(r.Source) || r.Blocks < 0 || r.Errors > r.Blocks {
		return invalid
	}
	block := r.Options.BlockBytes
	expectedBlocks := int64(0)
	if r.Attempted > 0 {
		if r.Sector <= 0 || (r.Attempted < r.Planned && r.Attempted%block != 0) {
			return invalid
		}
		if r.IsDevice && (r.Planned%int64(r.Sector) != 0 || block%int64(r.Sector) != 0) {
			return invalid
		}
		expectedBlocks = (r.Attempted-1)/block + 1
	}
	if r.Blocks != expectedBlocks || (r.Errors == 0 && r.Read != r.Attempted) {
		return invalid
	}
	remaining := r.Blocks - r.Errors
	for _, n := range r.Bins {
		if n < 0 || n > remaining {
			return invalid
		}
		remaining -= n
	}
	if remaining != 0 {
		return invalid
	}
	segmentBytes := ((r.Planned-1)/block/48 + 1) * block
	var bytes, offset int64
	var elapsed time.Duration
	for _, s := range r.Segments {
		length := min(segmentBytes, r.Attempted-offset)
		if s.Offset != offset || length <= 0 || s.ReadBytes < 0 || s.ReadBytes > length || s.Duration < 0 || s.Duration > r.Duration-elapsed {
			return invalid
		}
		offset += length
		bytes += s.ReadBytes
		elapsed += s.Duration
	}
	if offset != r.Attempted || bytes != r.Read || elapsed != r.Duration {
		return invalid
	}
	switch r.Status {
	case "failed", "cancelled":
		if r.Error == "" {
			return invalid
		}
	case "complete", "partial", "read_errors":
		if r.Options.DeviceID != "" && (!r.IsDevice || !r.matchesDeviceFingerprint() ||
			r.After == nil || r.After.DeviceID != r.Options.DeviceID || r.Latest != nil && r.Latest.DeviceID != r.Options.DeviceID) {
			return invalid
		}
		if serial := r.Options.Serial; serial != "" && (r.Before == nil || r.Before.Serial != serial) {
			return invalid
		}
		if r.Before != nil && r.Before.Serial != "" && (r.After == nil || r.After.Serial != r.Before.Serial) {
			return invalid
		}
		if r.IsDevice && (r.Before == nil || r.After == nil || r.Before.HasCriticalIssue() || r.Before.Source == "identity-conflict" || r.After.Source == "identity-conflict") {
			return invalid
		}
		if !r.IsDevice && (r.Before != nil || r.After != nil) {
			return invalid
		}
		if r.Error != "" || r.Attempted != r.Planned || r.Planned <= 0 || (r.Status == "complete" && !r.FullRead()) ||
			(r.Status == "partial" && (r.Planned == r.Size || r.Errors != 0)) || (r.Status == "read_errors" && r.Errors == 0) {
			return invalid
		}
	default:
		return invalid
	}
	return nil
}

func (r *Result) Summary() string {
	switch {
	case r.Status == "failed":
		return "检测中止"
	case r.Status == "cancelled":
		return "用户取消"
	case r.Errors > 0:
		return "发现读取错误"
	case r.Risk():
		return "SMART 提示风险"
	case !r.FullRead():
		return "仅覆盖指定范围"
	case !r.IsDevice:
		return "镜像读取完成"
	case r.Bins[4] > 0:
		return "读测完成，存在慢块"
	default:
		return "所选设备全范围读通"
	}
}

// ReportScreenshot is kept out of measurement JSON, grading and checkpoint data.
type ReportScreenshot struct {
	Name, SHA256 string
	PNG          []byte
}

func (s ReportScreenshot) PNGBase64() string {
	return base64.StdEncoding.EncodeToString(s.PNG)
}

func (r *Result) HTML(w io.Writer) error {
	return r.HTMLWithScreenshots(w, nil)
}

func (r *Result) HTMLWithScreenshots(w io.Writer, shots []ReportScreenshot) error {
	if err := r.Validate(); err != nil {
		return err
	}
	data := struct {
		*Result
		Speed, Min, Max float64
		Heights         []int
		Health          *disk.SmartHealth
		Screenshots     []ReportScreenshot
	}{Result: r, Health: r.After, Screenshots: shots}
	if data.Health == nil || !data.Health.Available || (len(data.Health.Attributes) == 0 && r.Before != nil && len(r.Before.Attributes) > 0) {
		data.Health = r.Before
	}
	data.Speed = Segment{ReadBytes: r.Read, Duration: r.Duration}.Speed()
	for i, s := range r.Segments {
		data.Max = max(data.Max, s.Speed())
		if i == 0 || s.Speed() < data.Min {
			data.Min = s.Speed()
		}
	}
	for _, s := range r.Segments {
		height := 0
		if data.Max > 0 {
			height = int(100 * s.Speed() / data.Max)
		}
		data.Heights = append(data.Heights, height)
	}
	return report.Execute(w, data)
}

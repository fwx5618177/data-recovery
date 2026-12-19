package surface

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"data-recovery/internal/disk"
)

// Policy is a versioned acceptance rule, not a prediction of remaining life.
// Zero-valued settings select the built-in profile, including on old reports.
type Policy struct {
	ReviewSlow int64 `json:"reviewSlow"`
	RejectSlow int64 `json:"rejectSlow"`
	FailErrors int64 `json:"failErrors"`
	ReviewWear int   `json:"reviewWear"`
	ReviewTemp int   `json:"reviewTemp"`
}

func (p Policy) Effective() Policy {
	if p.ReviewSlow == 0 {
		p.ReviewSlow = 1
	}
	if p.RejectSlow == 0 {
		p.RejectSlow = 16
	}
	if p.FailErrors == 0 {
		p.FailErrors = 3
	}
	if p.ReviewWear == 0 {
		p.ReviewWear = 90
	}
	if p.ReviewTemp == 0 {
		p.ReviewTemp = 55
	}
	return p
}

func (p Policy) Validate() error {
	p = p.Effective()
	if p.ReviewSlow < 1 || p.RejectSlow < p.ReviewSlow || p.FailErrors < 1 || p.ReviewWear < 1 || p.ReviewWear > 100 || p.ReviewTemp < 1 || p.ReviewTemp > 60 {
		return errors.New("定级规则无效，请检查慢块、错误、温度和磨损阈值")
	}
	return nil
}

type Assessment struct {
	Level   string   `json:"level"`
	Action  string   `json:"action"`
	Reasons []string `json:"reasons"`
	Policy  Policy   `json:"policy"`
	Version string   `json:"version"`
	Changes []string `json:"changes,omitempty"`
}

var wholeDrive = regexp.MustCompile(`^(?:/dev/(?:r?disk[0-9]+|[hs]d[a-z]+|vd[a-z]+|nvme[0-9]+n[0-9]+|mmcblk[0-9]+)|physicaldrive[0-9]+)$`)

func wholeDevice(path string) bool {
	path = strings.ToLower(path)
	for _, prefix := range []string{`\\.\`, `\\?\`} {
		path = strings.TrimPrefix(path, prefix)
	}
	return wholeDrive.MatchString(path)
}

func detailed(h *disk.SmartHealth) bool {
	if h == nil || !h.Available {
		return false
	}
	if h.CriticalWarning != nil && h.PercentageUsed != nil && h.MediaErrors != nil {
		return true
	}
	seen := map[uint8]bool{}
	for _, attr := range h.Attributes {
		seen[attr.ID] = true
	}
	return seen[5] && seen[197] && seen[198]
}

func (r *Result) Assess() *Assessment {
	p := r.Options.Policy.Effective()
	a := &Assessment{Policy: p, Version: "surface-grade/v1", Changes: r.Changes()}
	finish := func(level, action, reason string) *Assessment {
		a.Level, a.Action = level, action
		a.Reasons = append(a.Reasons, reason)
		return a
	}
	if r.Errors > 0 {
		a.Reasons = append(a.Reasons, fmt.Sprintf("发现 %d 个读取错误块", r.Errors))
	}
	if r.Bins[4] > 0 {
		a.Reasons = append(a.Reasons, fmt.Sprintf("有 %d 个块读取耗时至少 1 秒", r.Bins[4]))
	}
	if !r.IsDevice || !wholeDevice(r.Source) {
		return finish("UNKNOWN", "仅供读测参考", "镜像或分区不能代表整块硬盘的健康状态")
	}
	if r.Before != nil {
		for _, h := range []*disk.SmartHealth{r.Latest, r.After} {
			if h != nil && (h.Source == "identity-conflict" || r.Options.DeviceID != "" && h.DeviceID != r.Options.DeviceID || h.Serial != "" && h.Serial != r.Before.Serial) {
				return finish("UNKNOWN", "核查设备", "检测期间设备身份不一致")
			}
		}
	}
	if r.Errors >= p.FailErrors {
		return finish("F", "不予验收", "读取错误已达到拒收上限")
	}
	if r.Risk() {
		for _, h := range []*disk.SmartHealth{r.Before, r.Latest, r.After} {
			if h == nil || !h.HasCriticalIssue() {
				continue
			}
			if h.CriticalWarning != nil && *h.CriticalWarning != 0 {
				a.Reasons = append(a.Reasons, fmt.Sprintf("NVMe 关键警告 0x%02x", *h.CriticalWarning))
			}
			if h.PercentageUsed != nil {
				a.Reasons = append(a.Reasons, fmt.Sprintf("NVMe 已用寿命指标 %d%%", *h.PercentageUsed))
			}
			if h.UncorrectableErrors > 0 {
				a.Reasons = append(a.Reasons, fmt.Sprintf("不可校正错误 %d 次", h.UncorrectableErrors))
			}
			if h.PendingSectors > 0 || h.Reallocated > 0 {
				a.Reasons = append(a.Reasons, fmt.Sprintf("待映射 %d，已重映射 %d", h.PendingSectors, h.Reallocated))
			}
			break
		}
		return finish("D", "不予验收", "SMART 提示关键风险")
	}
	if r.Errors > 0 || r.Bins[4] >= p.RejectSlow {
		return finish("D", "不予验收", "存在读错或慢块数量达到拒收阈值")
	}
	for _, v := range r.Retests {
		if v.Error != "" {
			return finish("D", "不予验收", "精细复测发生读错")
		}
	}
	if !r.FullRead() || r.Error != "" {
		return finish("UNKNOWN", "核查任务", "缺少全范围读通记录")
	}
	if !detailed(r.Before) || !detailed(r.After) || !disk.ValidSerial(r.Before.Serial) || r.Before.Serial != r.After.Serial {
		return finish("UNKNOWN", "补充检测", "缺少完整的前后 SMART 关键属性或可核对的序列号")
	}
	review := r.Bins[4] >= p.ReviewSlow
	earlierDelay := false
	for _, pass := range r.History {
		if pass.Errors > 0 || pass.Slow >= p.RejectSlow || pass.Grade == "D" || pass.Grade == "F" {
			return finish("D", "不予验收", fmt.Sprintf("第 %d 轮存在拒收项", pass.Pass))
		}
		if pass.Grade == "UNKNOWN" {
			return finish("UNKNOWN", "核查任务", fmt.Sprintf("第 %d 轮缺少足够证据", pass.Pass))
		}
		if pass.Slow >= p.ReviewSlow || pass.Grade == "C" {
			review = true
			a.Reasons = append(a.Reasons, fmt.Sprintf("第 %d 轮存在复检项", pass.Pass))
		}
		earlierDelay = earlierDelay || pass.Grade == "B"
	}
	if increasedCRC(r.Before, r.After) {
		review = true
		a.Reasons = append(a.Reasons, "接口 CRC 错误计数增加")
	}
	if len(r.Alerts) > 1 {
		var nearby int
		for i, a := range r.Alerts {
			if i > 0 && a.Offset == r.Alerts[i-1].Offset+r.Alerts[i-1].Requested {
				nearby++
			}
		}
		if nearby > 0 {
			a.Reasons = append(a.Reasons, fmt.Sprintf("前 %d 条异常记录中有 %d 对连续偏移", len(r.Alerts), nearby))
		}
	}
	if r.PeakTemp >= p.ReviewTemp || max(r.Before.Temperature, r.After.Temperature) >= p.ReviewTemp {
		review = true
		a.Reasons = append(a.Reasons, "温度达到复核阈值")
	}
	for _, h := range []*disk.SmartHealth{r.Before, r.After} {
		if h.PercentageUsed != nil && int(*h.PercentageUsed) >= p.ReviewWear {
			review = true
			a.Reasons = append(a.Reasons, "NVMe 已用寿命指标达到复核阈值")
			break
		}
	}
	if review {
		return finish("C", "复检", "至少一项读测或健康指标需要复核")
	}
	if earlierDelay || r.Bins[3]+r.Bins[4] > 0 {
		return finish("B", "符合规则", "全盘读通，存在耗时至少 250 ms 的块，未达到复核阈值")
	}
	return finish("A", "符合规则", "全盘读通，未见 ≥250 ms 慢块和已知 SMART 风险")
}

type Round struct {
	Pass      int     `json:"pass"`
	ReadBytes int64   `json:"readBytes"`
	Speed     float64 `json:"speedMBps"`
	Slow      int64   `json:"slowBlocks"`
	Errors    int64   `json:"errorBlocks"`
	Grade     string  `json:"grade"`
}

func (r *Result) Round() Round {
	return Round{r.Pass, r.Read, Segment{ReadBytes: r.Read, Duration: r.Duration}.Speed(), r.Bins[4], r.Errors, r.Assess().Level}
}

// Changes compares only fields captured at both ends of the same run.
func (r *Result) Changes() []string {
	b, a := r.Before, r.After
	if b == nil || a == nil || !b.Available || !a.Available || !disk.ValidSerial(b.Serial) || b.Serial != a.Serial {
		return nil
	}
	var changes []string
	for _, field := range []struct {
		id   int
		name string
	}{{194, "温度"}, {5, "重映射"}, {197, "待映射"}, {198, "不可校正"}, {199, "接口 CRC"}} {
		left, right := smartMetric(b, field.id), smartMetric(a, field.id)
		if left != "—" && right != "—" && left != right {
			changes = append(changes, fmt.Sprintf("%s %s → %s", field.name, left, right))
		}
	}
	if b.PercentageUsed != nil && a.PercentageUsed != nil && *b.PercentageUsed != *a.PercentageUsed {
		changes = append(changes, fmt.Sprintf("已用寿命 %d%% → %d%%", *b.PercentageUsed, *a.PercentageUsed))
	}
	return changes
}

func increasedCRC(before, after *disk.SmartHealth) bool {
	for _, b := range before.Attributes {
		if b.ID != 199 {
			continue
		}
		for _, a := range after.Attributes {
			if a.ID == 199 && a.Raw > b.Raw {
				return true
			}
		}
	}
	return false
}

package main

import (
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
)

// Compare operator-labelled cases with proposed policies without modifying
// live acceptance rules, changing the reports or opening any measured device.
type calibrationCase struct {
	File     string   `json:"file"`
	Expected string   `json:"expected"`
	Actual   string   `json:"actual"`
	Reasons  []string `json:"reasons"`
}
type policyScore struct {
	Name          string                    `json:"name"`
	Policy        surface.Policy            `json:"policy"`
	Matches       int                       `json:"matches"`
	FalsePass     int                       `json:"falsePass"`
	Unknown       int                       `json:"unknown"`
	Matrix        map[string]map[string]int `json:"matrix"`
	Disagreements []calibrationCase         `json:"disagreements"`
}
type calibration struct {
	Schema          string         `json:"schema"`
	Samples         int            `json:"samples"`
	DistinctDevices int            `json:"distinctDevices"`
	Scores          []*policyScore `json:"scores"`
	Warnings        []string       `json:"warnings,omitempty"`
}

func (score *policyScore) measure(name, want string, r *surface.Result) {
	view := *r
	view.Options.Policy = score.Policy
	verdict := view.Assess()
	got := verdict.Level
	if score.Matrix[want] == nil {
		score.Matrix[want] = map[string]int{}
	}
	score.Matrix[want][got]++
	if got == "UNKNOWN" {
		score.Unknown++
	}
	if got == want {
		score.Matches++
		return
	}
	if (got == "A" || got == "B") && want != "A" && want != "B" {
		score.FalsePass++
	}
	score.Disagreements = append(score.Disagreements, calibrationCase{name, want, got, verdict.Reasons})
}

func calibrate(args []string) (any, error) {
	f := flag.NewFlagSet("grade-calibrate", flag.ContinueOnError)
	out := calibration{Schema: "data-recovery.calibration/v1"}
	add := func(name string, p surface.Policy) {
		out.Scores = append(out.Scores, &policyScore{Name: name, Policy: p.Effective(), Matrix: map[string]map[string]int{}})
	}
	add("default", surface.Policy{})
	f.Func("candidate", "待评估规则 JSON，可重复", func(path string) error {
		if len(out.Scores) > 8 {
			return errors.New("至多比较 8 组候选策略")
		}
		var p surface.Policy
		if err := loadPolicy(path, &p); err != nil {
			return err
		}
		add(path, p)
		return nil
	})
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() != 1 || strings.HasPrefix(f.Arg(0), "-") {
		return nil, errors.New("请指定人工标注的 CSV 文件")
	}
	path, err := filepath.Abs(f.Arg(0))
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return nil, errors.New("标注文件必须为不超过 1 MiB 的普通文件")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader := csv.NewReader(io.LimitReader(file, 1<<20))
	reader.FieldsPerRecord = 2
	header, err := reader.Read()
	if err != nil || strings.TrimPrefix(header[0], "\ufeff") != "result" || header[1] != "expected" {
		return nil, errors.New("表头必须是 result,expected")
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	seen, hardware := map[string]bool{}, map[string]bool{}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name, expected := filepath.Clean(row[0]), strings.TrimSpace(row[1])
		if !filepath.IsLocal(name) || seen[name] || !slices.Contains(gradeLevels, expected) || out.Samples >= 4096 {
			return nil, fmt.Errorf("标注第 %d 行无效、重复或超过 4096 项", out.Samples+2)
		}
		p := filepath.Join(dir, name)
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil || p != resolved {
			return nil, fmt.Errorf("请检查标注路径 %s，不能使用符号链接", name)
		}
		r, err := surface.Load(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if r.Pass > 1 || len(r.History) != 0 {
			return nil, fmt.Errorf("%s 请使用首轮原始结果，避免后续轮次沿用旧策略", name)
		}
		if r.IsDevice && r.Before != nil && disk.ValidSerial(r.Before.Serial) {
			hardware[r.Before.Serial] = true
		}
		seen[name] = true
		out.Samples++
		for _, score := range out.Scores {
			score.measure(name, expected, r)
		}
	}
	if out.Samples == 0 {
		return nil, errors.New("标注文件没有样本")
	}
	out.DistinctDevices = len(hardware)
	if out.DistinctDevices < out.Samples {
		out.Warnings = append(out.Warnings, "含重复设备或无法核对设备身份的记录。样本数不等于独立实盘数。")
	}
	if out.DistinctDevices == 0 {
		out.Warnings = append(out.Warnings, "没有带序列号的设备记录，不能据此标定硬盘验收阈值。")
	}
	return out, nil
}

package surfacebatch

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
)

type Item struct {
	Disposition       string              `json:"disposition,omitempty"`
	PreviousDirectory string              `json:"previousDirectory,omitempty"`
	Grade             *surface.Assessment `json:"grade,omitempty"`
	Pass              int                 `json:"pass,omitempty"`
	Size              int64               `json:"sizeBytes"`
	Source            string              `json:"source"`
	Model             string              `json:"model,omitempty"`
	Serial            string              `json:"serial,omitempty"`
	SmartAvailable    bool                `json:"smartAvailable"`
	ID                string              `json:"id"`
	Directory         string              `json:"directory"`
	Status            string              `json:"status"`
	FullRead          bool                `json:"fullRead"`
	Risk              bool                `json:"smartRisk"`
	ReadBytes         int64               `json:"readBytes"`
	Errors            int64               `json:"errorBlocks"`
	Slow              int64               `json:"slowBlocks"`
	Error             string              `json:"error,omitempty"`
}

type Batch struct {
	Counts    map[string]int `json:"gradeCounts"`
	Status    string         `json:"status"`
	Error     string         `json:"error,omitempty"`
	Schema    string         `json:"schema"`
	Output    string         `json:"output"`
	Requested int            `json:"requested"`
	Items     []Item         `json:"items"`
}

type Request struct {
	Authorization             *Authorization `json:"-"`
	ResumeBatch               string
	resume                    *resumeState
	images                    []imageStamp
	Progress                  func(index int, r *surface.Result) error
	Offline, PDF              bool
	Root, Prefix              string
	Paths, Serials, DeviceIDs []string
	Jobs                      int
	Opt                       surface.Options
}

func (req Request) Validate() error {
	_, err := req.preflight()
	if err == nil && req.Authorization != nil {
		err = req.Authorization.checkSources(&req)
	}
	if req.resume != nil {
		req.resume.close()
	}
	return err
}

func (req *Request) validate() error {
	paths, serials, offline, root := req.Paths, req.Serials, req.Offline, req.Root
	if !filepath.IsAbs(root) || strings.TrimSpace(req.Prefix) == "" || len(paths) < 1 || len(paths) > 1024 || req.Jobs < 1 || req.Jobs > 8 || len(serials) != 0 && len(serials) != len(paths) || len(paths) > 1 && (req.Opt.ResumeFrom != "" || req.Opt.Serial != "") {
		return errors.New("批次目录、编号、来源、序列号或并发参数不正确")
	}
	if err := checkDeviceIDs(paths, req.DeviceIDs); err != nil {
		return err
	}
	if !offline {
		if err := req.Opt.Validate(); err != nil {
			return err
		}
	}
	var err error
	seen := map[string]bool{}
	serialSet := map[string]bool{}
	for _, serial := range serials {
		if serial == "" {
			continue
		}
		if !disk.ValidSerial(serial) || serialSet[strings.ToUpper(serial)] {
			return errors.New("序列号无效或重复")
		}
		serialSet[strings.ToUpper(serial)] = true
	}
	for i, p := range paths {
		if strings.TrimSpace(p) == "" || strings.HasPrefix(p, "-") {
			return errors.New("请将选项放在所有输入路径前")
		}
		if !disk.IsDevicePath(p) {
			p, err = filepath.Abs(p)
			if err != nil {
				return err
			}
		}
		if resolved, e := filepath.EvalSymlinks(p); e == nil {
			p = resolved
		} else if !disk.IsDevicePath(p) {
			p = resolveParent(p)
		}
		key := p
		if runtime.GOOS == "windows" {
			key = strings.ToLower(p)
			if strings.HasPrefix(key, `\\?\physicaldrive`) {
				key = `\\.\` + key[4:]
			}
		}
		if runtime.GOOS == "darwin" && strings.HasPrefix(p, "/dev/rdisk") {
			key = "/dev/disk" + strings.TrimPrefix(p, "/dev/rdisk")
		}
		if seen[key] {
			return fmt.Errorf("输入重复: %s", p)
		}
		seen[key] = true
		paths[i] = p
		if len(serials) > 0 && disk.IsDevicePath(p) != (serials[i] != "" || req.DeviceIDAt(i) != "") {
			return errors.New("实体盘需要可核对的序列号或硬件标识，镜像应留空")
		}
		if offline {
			if disk.IsDevicePath(p) {
				return errors.New("离线报告仅接受 result.json 文件")
			}
		} else if len(paths) > 1 && disk.IsDevicePath(p) && len(serials) == 0 && req.DeviceIDAt(i) == "" {
			return errors.New("批量检测实体盘需逐盘 --serial 校验")
		} else if err = disk.ValidateOutputPath(p, root); err != nil {
			return err
		}
	}

	return nil
}

func Run(ctx context.Context, p Request) (b *Batch, err error) {
	plan, err := p.preflight()
	if p.resume != nil {
		defer p.resume.close()
	}
	if err != nil {
		return nil, err
	}
	if p.Authorization != nil {
		if err = p.Authorization.checkSources(&p); err != nil {
			return nil, err
		}
		err = p.Authorization.mkdir(p.Root)
	} else if err = os.MkdirAll(filepath.Dir(p.Root), 0700); err == nil {
		err = os.Mkdir(p.Root, 0700)
	}
	if err != nil {
		return nil, err
	}
	b = &Batch{Schema: "data-recovery.batch/v1", Output: p.Root, Requested: len(p.Paths), Status: "running"}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	guard, e := surface.WatchDirectory(p.Root)
	if e != nil {
		b.Status, b.Error = "failed", e.Error()
		return b, e
	}
	defer guard.Close()
	lock, err := surface.ClaimDirectory(p.Root, true)
	if err != nil {
		b.Status, b.Error = "failed", err.Error()
		return b, err
	}
	defer lock.Close()
	digest, err := p.savePlan(plan, guard)
	if err != nil {
		b.Status, b.Error = "failed", err.Error()
		return b, err
	}
	task, err := startTracking(ctx, p.Root, b.Requested, stop, guard, digest)
	if err != nil {
		b.Status, b.Error = "failed", err.Error()
		return b, err
	}
	save := func() error {
		if e := guard.Check(); e != nil {
			return e
		}
		return surface.SaveJSON(filepath.Join(p.Root, "index.json"), b)
	}
	var fatal error
	defer func() {
		fatal = errors.Join(fatal, task.stopUpdates())
		b.Status = "complete"
		if fatal != nil {
			b.Status = "failed"
			err = errors.Join(err, fatal)
		} else if ctx.Err() != nil {
			b.Status = "cancelled"
			err = errors.Join(err, ctx.Err())
		} else if err != nil {
			b.Status = "failed"
		}
		if err != nil {
			b.Error = err.Error()
		}
		if e := save(); e != nil {
			err = errors.Join(err, e)
			b.Status, b.Error = "failed", err.Error()
		}
		task.info.Status, task.info.Error = b.Status, b.Error
		if e := task.write(); e != nil {
			err = errors.Join(err, e)
			b.Status, b.Error = "failed", err.Error()
			err = errors.Join(err, save())
		}
	}()
	type outcome struct {
		pos    int
		result Item
		err    error
	}
	queue := make(chan int)
	outcomes := make(chan outcome)
	var wg sync.WaitGroup
	for range min(p.Jobs, len(p.Paths)) {
		wg.Go(func() {
			for i := range queue {
				if !task.ready(ctx) {
					return
				}
				it, e := p.one(ctx, i, task)
				outcomes <- outcome{i, it, e}
			}
		})
	}
	go func() {
		defer close(queue)
		for i := range p.Paths {
			select {
			case <-ctx.Done():
				return
			case queue <- i:
			}
		}
	}()
	go func() { wg.Wait(); close(outcomes) }()
	var failures []error
	completed := make([]*Item, len(p.Paths))
	for v := range outcomes {
		completed[v.pos] = &v.result
		b.Items = b.Items[:0]
		b.Counts = map[string]int{"A": 0, "B": 0, "C": 0, "D": 0, "F": 0, "UNKNOWN": 0}
		for _, it := range completed {
			if it != nil {
				b.Items = append(b.Items, *it)
				level := "UNKNOWN"
				if it.Grade != nil {
					level = it.Grade.Level
				}
				b.Counts[level]++
			}
		}
		if v.err != nil {
			failures = append(failures, v.err)
		}
		if errors.Is(v.err, errUnsafeOutput) {
			fatal = v.err
			stop()
			continue
		}
		if fatal != nil {
			continue
		}
		if e := save(); e != nil {
			fatal = e
			stop()
			failures = append(failures, e)
		}
	}
	if e := guard.Check(); e != nil {
		return b, e
	}
	if ctx.Err() == nil {
		html := filepath.Join(p.Root, "summary.html")
		if e := surface.WriteAtomic(html, func(w io.Writer) error { return batchReport.Execute(w, b) }); e != nil {
			failures = append(failures, e)
		} else if p.PDF {
			failures = append(failures, surface.PrintPDF(ctx, html, filepath.Join(p.Root, "summary.pdf")))
		}
	}
	return b, errors.Join(failures...)
}

var errUnsafeOutput = errors.New("无法确认输出目录安全")

func (p *Request) one(ctx context.Context, i int, t *tracker) (Item, error) {
	path := p.Paths[i]
	opt := p.optionsAt(i)
	id := fmt.Sprintf("%s-%02d", p.Prefix, i+1)
	dir := filepath.Join(p.Root, fmt.Sprintf("%03d", i+1))
	it := Item{ID: id, Source: path, Directory: dir, Status: "failed"}
	if err := t.guard.Check(); err != nil {
		return it, errors.Join(errUnsafeOutput, err)
	}
	var res *surface.Result
	var err error
	progress := func(r *surface.Result) error {
		if p.Progress != nil {
			return p.Progress(i, r)
		}
		return nil
	}
	if p.Offline {
		res, err = surface.Load(path)
		if err == nil {
			err = os.Mkdir(dir, 0700)
		}
		if err == nil {
			err = surface.Export(ctx, dir, res, p.PDF)
		}
	} else {
		if err = disk.ValidateOutputPath(path, dir); err != nil {
			it.Error = err.Error()
			return it, errors.Join(errUnsafeOutput, err)
		}
		if p.resume != nil {
			step := p.resume.steps[i]
			it.Disposition, it.PreviousDirectory = step.Action, step.Original
			switch step.Action {
			case "resumed":
				if _, err = step.load(); err != nil {
					it.Error = err.Error()
					return it, err
				}
				opt.ResumeFrom = step.snapshot
			case "blocked", "reused":
				res, err = p.replay(ctx, dir, step, progress)
			}
		}
		if it.Disposition != "blocked" && it.Disposition != "reused" {
			if !disk.IsDevicePath(path) && !p.images[i].matches(path) {
				now := time.Now()
				res = &surface.Result{ID: id, Source: path, Pass: 1, Schema: surface.Schema, Status: "failed", Options: opt, Platform: runtime.GOOS + "/" + runtime.GOARCH, Started: now, Finished: now, Error: "镜像不可用或已变化，未开始读取"}
				res.Grade = res.Assess()
				err = p.publish(ctx, dir, res, progress)
			} else {
				hooks := surface.Hooks{Wait: t.ready, Progress: progress}
				if p.Authorization != nil && !disk.IsDevicePath(path) {
					hooks.CheckImage = p.Authorization.Sources[i].checkImage
				}
				res, err = surface.Run(ctx, id, path, dir, opt, p.PDF, hooks)
			}
		}
	}
	if res != nil {
		it.Source = res.Source
		if res.Before != nil {
			it.Model, it.Serial = res.Before.Model, res.Before.Serial
		}
		it.SmartAvailable = res.Before != nil && res.After != nil && res.Before.Available && res.After.Available
		it.ID, it.Status, it.FullRead, it.Risk = res.ID, res.Status, res.FullRead(), res.Risk()
		it.ReadBytes, it.Errors, it.Slow, it.Error = res.Read, res.Errors, res.Bins[4], res.Error
		it.Grade, it.Size = res.Grade, res.Size
		it.Pass = res.Pass
	}
	if err != nil {
		it.Error = errors.Join(err, nonempty(it.Error)).Error()
	}
	if err != nil || (!p.Offline && (it.Status == "failed" || it.Status == "cancelled" || it.Errors > 0 || it.Risk)) {
		return it, fmt.Errorf("%s %s (errors=%d): %s", it.ID, it.Status, it.Errors, it.Error)
	}
	return it, nil
}

func nonempty(msg string) error {
	if msg != "" {
		return errors.New(msg)
	}
	return nil
}

var batchReport = template.Must(template.New("summary").Parse(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>批次检测汇总</title>
<style>@page{size:A4 landscape;margin:15mm}body{font:14px/1.6 "PingFang SC","Microsoft YaHei",sans-serif;color:#182f42;margin:3%}h1{color:#135f56;border-top:3px solid;padding-top:16px}table{width:100%;border-collapse:collapse;text-align:left}th{background:#eaf4f1;white-space:nowrap}th:first-child{width:26%}th:last-child{width:25%}th:nth-child(6){min-width:90px}.levels{display:flex;margin:20px 0;gap:8px}.levels span{flex:1;background:#eef4f3;padding:8px 12px;font-weight:600;color:#186d61}body{print-color-adjust:exact;-webkit-print-color-adjust:exact}td,th{padding:8px;border-bottom:1px solid #cadad9;overflow-wrap:anywhere}tr{break-inside:avoid}small{display:block;color:#4d6278}b{color:#a33}h3{margin-bottom:4px}</style>
<h1>硬盘只读检测 · 批次汇总</h1>
<p>已记录 {{len .Items}} / {{.Requested}} 个来源。分级依据各盘保存的检测规则。UNKNOWN 表示缺少足够证据，不能作为合格结论。</p>
<div class="levels">{{range $key,$n:=.Counts}}<span>{{$key}}　{{$n}}</span>{{end}}</div>
<table><thead><tr><th>编号与来源</th><th>读测状态</th><th>实读 / 容量（B）</th><th>读错</th><th>≥1 秒</th><th>SMART</th><th>等级与处理建议</th></tr></thead>
{{range .Items}}<tr><td>{{.ID}}　{{.Model}}{{if .Disposition}}<small>{{if eq .Disposition "reused"}}沿用原记录{{else if eq .Disposition "resumed"}}断点继续{{else if eq .Disposition "blocked"}}未重试{{else}}本次新测{{end}}</small>{{end}}<small>{{if .Serial}}{{.Serial}}{{else}}{{.Source}}{{end}}</small></td>
<td>{{.Status}}{{if .FullRead}} · 全范围{{end}}</td><td>{{.ReadBytes}} / {{.Size}}</td><td>{{.Errors}}</td><td>{{.Slow}}</td>
<td>{{if .Risk}}风险{{else if .SmartAvailable}}已获取{{else}}未完整获取{{end}}</td><td>{{with .Grade}}{{.Level}} · {{.Action}}{{range .Reasons}}<small>{{.}}</small>{{end}}{{else}}未定级{{end}}</td></tr>
{{if .Error}}<tr><td colspan="7"><b>{{.Error}}</b></td></tr>{{end}}{{end}}</table>
<p>请保留原始批次索引 index.json 和每盘 result.json。复测和多轮比较见单盘报告。读测结果不能用于预测剩余使用寿命。</p></html>`))

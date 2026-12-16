package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
)

func diagnosticCommand(command string, args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	enc := json.NewEncoder(os.Stdout)
	job := backgroundJob{Args: args}
	if command == "surface" && len(args) == 0 && os.Getenv("DR_SURFACE_JOB_ID") != "" {
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&job); err != nil {
			return 2
		}
	}
	switch command {
	case "drives":
		if len(args) != 0 {
			_ = enc.Encode(map[string]any{"status": "invalid", "error": "drives 不接受参数"})
			return 2
		}
		drives, err := disk.ListDrives()
		if err != nil {
			_ = enc.Encode(map[string]any{"status": "failed", "error": err.Error()})
			return 1
		}
		dieIf(enc.Encode(drives), "encode")
	case "smart":
		historical := len(args) == 2 && args[1] == "--historical"
		if historical {
			args = args[:1]
		}
		if len(args) != 1 || !disk.IsDevicePath(args[0]) {
			_ = enc.Encode(map[string]any{"status": "invalid", "error": "smart 需要一个设备路径"})
			return 2
		}
		h := surface.Smart(ctx, args[0])
		if historical {
			ref, ok := cohortFor(h)
			result := map[string]any{"smart": h, "historicalAvailable": ok}
			if ok {
				result["historical"] = ref
			} else {
				result["reason"] = "缺少有效 ATA 5、197 属性或设备不适用"
			}
			dieIf(enc.Encode(result), "encode")
		} else {
			dieIf(enc.Encode(h), "encode")
		}
		if ctx.Err() != nil {
			return 130
		}
		if h == nil || !h.Available || h.HasCriticalIssue() {
			return 1
		}
	default:
		b, err := job.run(ctx, command == "surface-report")
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		if b != nil {
			dieIf(enc.Encode(b), "encode")
		} else if err != nil {
			_ = enc.Encode(map[string]any{"status": "invalid", "error": err.Error()})
		}
		if ctx.Err() != nil || b != nil && b.Status == "cancelled" {
			return 130
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			if b == nil {
				return 2
			}
			return 1
		}
	}
	return 0
}

func runBatch(ctx context.Context, offline bool, args []string) (*surfacebatch.Batch, error) {
	return backgroundJob{Args: args}.run(ctx, offline)
}

func (job backgroundJob) run(ctx context.Context, offline bool) (*surfacebatch.Batch, error) {
	p, err := job.parse(offline)
	if err != nil {
		return nil, err
	}
	return surfacebatch.Run(ctx, *p)
}

func parseBatch(offline bool, args []string) (*surfacebatch.Request, error) {
	return backgroundJob{Args: args}.parse(offline)
}

func (job backgroundJob) parse(offline bool) (*surfacebatch.Request, error) {
	args := job.Args
	if job.Authorization != nil {
		if err := job.Authorization.CheckRoot(); err != nil {
			return nil, err
		}
	}
	name := "surface"
	if offline {
		name = "surface-report"
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	output := flags.String("output", "", "必填，全新批次目录")
	pdf := flags.Bool("pdf", false, "另存 PDF，需要本机 Chrome 或 Edge")
	jobs := flags.Int("jobs", 1, "并发设备数 1–8")
	var opt surface.Options
	var serials []string
	var policyPath, resumeBatch string
	var kib int64
	prefix := "HDD"
	if !offline {
		flags.StringVar(&prefix, "id", "HDD", "报告编号前缀")
		flags.Int64Var(&kib, "block-kib", 1024, "单次读块 KiB")
		flags.Int64Var(&opt.LimitBytes, "limit-bytes", 0, "仅测前 N 字节，默认读完整个来源")
		flags.DurationVar(&opt.Timeout, "timeout", 10*time.Second, "单块读取超时")
		flags.Int64Var(&opt.MaxErrors, "max-errors", 16, "累计错误上限")
		flags.Func("serial", "按输入顺序为每盘分别传入序列号", func(s string) error {
			if strings.TrimSpace(s) == "" {
				return errors.New("空序列号")
			}
			serials = append(serials, s)
			return nil
		})
		flags.StringVar(&opt.Mode, "mode", "full", "full / quick / deep / random")
		flags.IntVar(&opt.Passes, "passes", 1, "轮数 1–5")
		flags.BoolVar(&opt.RequireSmart, "require-smart", false, "缺少 SMART 时停止")
		flags.DurationVar(&opt.SmartInterval, "smart-interval", time.Minute, "SMART 巡检间隔")
		flags.StringVar(&resumeBatch, "resume-batch", "", "从原批次目录恢复，按原顺序重新指定来源和序列号")
		flags.StringVar(&opt.ResumeFrom, "resume-from", "", "续扫旧 progress.json，仍需显式指定单个来源")
		flags.StringVar(&policyPath, "policy", "", "自定义分级规则 JSON")

	}
	seenOptions := map[string]bool{}
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			name, val, set := strings.Cut(strings.TrimLeft(a, "-"), "=")
			switch name {
			case "pdf", "require-smart":
				if !set && i+1 < len(args) && (args[i+1] == "true" || args[i+1] == "false") {
					return nil, fmt.Errorf("--%s 请用 --%s=true 或 --%s=false", name, name, name)
				}
			case "", "h", "help":
			default:
				if set && strings.TrimSpace(val) == "" || !set && (i+1 == len(args) || strings.HasPrefix(args[i+1], "-")) {
					return nil, fmt.Errorf("请检查 --%s 及其参数值", name)
				}
			}
			if name != "serial" && seenOptions[name] {
				return nil, fmt.Errorf("重复选项 %s", name)
			}
			seenOptions[name] = true
		}
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(*output) == "" || flags.NArg() == 0 || strings.TrimSpace(prefix) == "" || len(serials) > 0 && len(serials) != flags.NArg() || *jobs < 1 || *jobs > 8 || flags.NArg() > 1024 {
		return nil, errors.New("需要 --output 新目录、1–1024 个输入、--jobs 1–8，使用 --serial 时须对每个输入分别提供")
	}
	if !offline {
		if kib < 4 || kib > 16384 {
			return nil, errors.New("块大小超出限制")
		}
		opt.BlockBytes = kib * 1024
		if opt.Passes < 1 || opt.SmartInterval < time.Second {
			return nil, errors.New("轮数和间隔不能为零")
		}
		if policyPath != "" {
			if err := loadPolicy(policyPath, &opt.Policy); err != nil {
				return nil, err
			}
		}
		if resumeBatch != "" {
			for k := range seenOptions {
				switch k {
				case "resume-batch", "output", "pdf", "jobs", "serial":
				default:
					return nil, errors.New("整批续扫自动使用原模式、编号和检测参数，不可与单盘续扫或新配置混用")
				}
			}
			absolute, e := filepath.Abs(resumeBatch)
			if e != nil {
				return nil, e
			}
			resumeBatch = absolute
		}
		if opt.ResumeFrom != "" {
			if flags.NArg() != 1 {
				return nil, errors.New("只能按单盘断点续扫")
			}
			prev, err := surface.LoadCheckpoint(opt.ResumeFrom)
			if err != nil {
				return nil, err
			}
			for k := range seenOptions {
				switch k {
				case "resume-from", "output", "pdf", "id", "jobs", "serial":
				default:
					return nil, errors.New("续扫自动沿用原参数，请勿重复指定检测配置")
				}
			}
			if len(serials) > 0 && serials[0] != prev.Fingerprint {
				return nil, errors.New("断点序列号不匹配")
			}
			serials = nil
			resume := opt.ResumeFrom
			opt = prev.Options
			opt.ResumeFrom = resume
		}
		if err := opt.Validate(); err != nil {
			return nil, err
		}
	}
	root, err := filepath.Abs(*output)
	if err != nil {
		return nil, err
	}
	paths := flags.Args()
	p := &surfacebatch.Request{Authorization: job.Authorization, ResumeBatch: resumeBatch, Offline: offline, PDF: *pdf, Root: root, Prefix: prefix, Paths: paths, Serials: serials, Jobs: *jobs, Opt: opt}
	return p, p.Validate()
}

func saveJSON(path string, v any) error { return surface.SaveJSON(path, v) }

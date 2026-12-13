package importcli

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"data-recovery/internal/surfaceimport"
)

func Import(args []string) (any, error) {
	flags := flag.NewFlagSet("surface-import", flag.ContinueOnError)
	var options surfaceimport.Options
	flags.StringVar(&options.Output, "output", "", "新报告目录")
	flags.StringVar(&options.Format, "format", "auto", "auto / hdtune / victoria")
	flags.BoolVar(&options.PDF, "pdf", false, "另存整批 PDF")
	flags.Func("native", "本项目 result.json，可重复", func(path string) error {
		if strings.TrimSpace(path) == "" || strings.HasPrefix(path, "-") {
			return errors.New("无效的原生结果路径")
		}
		options.Native = append(options.Native, path)
		return nil
	})
	options.Attachments = map[int]int{}
	flags.Func("attach", "截图序号=在前的报告序号，人工关联，可重复", func(value string) error {
		left, right, ok := strings.Cut(value, "=")
		shot, e := strconv.Atoi(left)
		record, n := strconv.Atoi(right)
		if !ok || e != nil || n != nil || shot > 256 || record <= 0 || shot <= record || options.Attachments[shot] != 0 {
			return errors.New("请使用 --attach 截图序号=报告序号，从 1 起，先列报告再列截图，每张图只能指定一次")
		}
		options.Attachments[shot] = record
		return nil
	})
	seen := map[string]bool{}
	for _, arg := range args {
		k, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if strings.HasPrefix(arg, "-") && k != "native" && k != "attach" {
			if seen[k] {
				return nil, errors.New("请勿重复指定 --" + k)
			}
			seen[k] = true
		}
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if strings.HasPrefix(options.Output, "-") {
		return nil, errors.New("请指定新的输出目录")
	}
	options.Files = flags.Args()
	for _, f := range options.Files {
		if strings.HasPrefix(f, "-") {
			return nil, errors.New("选项必须放在所有输入文件之前")
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	batch, err := surfaceimport.Run(ctx, options)
	if batch == nil {
		return nil, err
	}
	return batch, err
}

func Verify(args []string) (any, error) {
	flags := flag.NewFlagSet("surface-verify", flag.ContinueOnError)
	var digest, capture, receipt string
	for name, field := range map[string]*string{"capture": &capture, "receipt-sha256": &receipt} {
		flags.Func(name, "Windows 采集目录与独立回执摘要", func(s string) error {
			if *field != "" || strings.TrimSpace(s) == "" || strings.HasPrefix(s, "-") {
				return errors.New("不可重复或省略采集参数")
			}
			*field = s
			return nil
		})
	}
	flags.Func("sha256", "单独留存的 index.json SHA-256", func(v string) error {
		if digest != "" || v == "" {
			return errors.New("--sha256 只能指定一次且不可留空")
		}
		digest = v
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 1 || strings.HasPrefix(flags.Arg(0), "-") {
		return nil, errors.New("surface-verify 需要单个本地导入目录")
	}
	var v *surfaceimport.Verification
	var err error
	if capture != "" || receipt != "" {
		if capture == "" || receipt == "" {
			return nil, errors.New("--capture 与 --receipt-sha256 须成对提供")
		}
		v, err = surfaceimport.VerifyCapture(flags.Arg(0), digest, capture, receipt)
	} else {
		v, err = surfaceimport.Verify(flags.Arg(0), digest)
	}
	if v == nil {
		return nil, err
	}
	return v, err
}

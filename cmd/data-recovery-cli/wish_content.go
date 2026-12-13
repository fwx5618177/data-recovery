package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"data-recovery/internal/targetrecovery"
)

// contentCommand accepts no output location and cannot initiate recovery.
func contentCommand(args []string) (any, error) {
	f := flag.NewFlagSet("wish content", flag.ContinueOnError)
	var source, report, review, approval string
	var ids, terms []string
	var opts targetrecovery.ContentOptions
	var ocrSet bool
	f.BoolFunc("ocr", "在本机隔离环境中识别图片和未提取文字的 PDF 页面", func(v string) error {
		if ocrSet || (v != "true" && v != "false") {
			return errors.New("请仅指定一次 --ocr")
		}
		opts.OCR, ocrSet = v == "true", true
		return nil
	})
	for key, dst := range map[string]*string{"source": &source, "report": &report, "review": &review, "approve": &approval} {
		f.Func(key, key, func(value string) error {
			if *dst != "" || strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
				return errors.New("参数为空或重复")
			}
			*dst = value
			return nil
		})
	}
	add := func(name string, values *[]string, maximum int) {
		f.Func(name, "可重复给出", func(value string) error {
			if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") || slices.Contains(*values, value) || len(*values) >= maximum {
				return errors.New("不能给出空项、重复项或超出数量限制")
			}
			*values = append(*values, value)
			return nil
		})
	}
	add("id", &ids, targetrecovery.MaxContentIDs)
	add("term", &terms, targetrecovery.MaxContentTerms)
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() != 0 || source == "" || report == "" || review == "" || approval == "" || len(ids) == 0 || len(terms) == 0 {
		return nil, errors.New("正文复核需要 --source、--report、--review、--approve、--id 和 --term")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	r, err := loadReview(review, approval)
	if err != nil {
		return nil, err
	}
	return nonNil(targetrecovery.SearchContentWithOptions(ctx, report, r.Query, source, approval, ids, terms, opts))
}

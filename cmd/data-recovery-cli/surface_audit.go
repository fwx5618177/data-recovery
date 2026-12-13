package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"data-recovery/internal/surfacebatch"
)

func surfaceAuditCommand(args []string) (any, error) {
	f := flag.NewFlagSet("surface-audit", flag.ContinueOnError)
	var pin string
	f.Func("sha256", "之前独立保存的清单摘要", func(v string) error {
		if pin != "" || v == "" {
			return errors.New("请指定一次有效的 SHA-256 摘要")
		}
		pin = v
		return nil
	})
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() != 1 {
		return nil, errors.New("用法 surface-audit [--sha256 DIGEST] BATCH")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return nonNil(surfacebatch.Audit(ctx, f.Arg(0), pin))
}

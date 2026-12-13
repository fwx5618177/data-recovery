package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"data-recovery/internal/surfacebatch"
)

func waitCommand(args []string) (any, error) {
	f := flag.NewFlagSet("task-wait", flag.ContinueOnError)
	var id string
	var limit time.Duration
	invalid := errors.New("task-wait 需要 --id ID [--timeout 12h] BATCH，等待时限为 1 秒至 30 天")
	f.Func("id", "启动时返回的任务 ID", func(s string) error {
		if id != "" || strings.TrimSpace(s) == "" || strings.HasPrefix(s, "-") {
			return invalid
		}
		id = s
		return nil
	})
	f.Func("timeout", "默认 12h，等待超时不会终止扫描", func(s string) error {
		d, e := time.ParseDuration(s)
		if limit != 0 || e != nil || d < time.Second || d > 30*24*time.Hour {
			return invalid
		}
		limit = d
		return nil
	})
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() != 1 || id == "" || strings.HasPrefix(f.Arg(0), "-") {
		return nil, invalid
	}
	if limit == 0 {
		limit = 12 * time.Hour
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	task, err := surfacebatch.Wait(ctx, f.Arg(0), id)
	if err == nil && task.Status != "complete" {
		err = errors.New("任务尚未成功完成，请检查 status 和各盘结果")
	}
	return nonNil(task, err)
}

package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"data-recovery/internal/wish"
)

func historyCommand(args []string) (any, error) {
	f := flag.NewFlagSet("wish "+args[0], flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() { _, _ = os.Stderr.WriteString(wishUsage) }
	bad := errors.New("请核对目录、观测次数、间隔和月份，参数不可重复")
	var paths []string
	var out, offers string
	var days, months, count int
	var interval time.Duration
	var load bool
	list := func(v string) error {
		if len(paths) >= 4096 || strings.HasPrefix(v, "-") || strings.TrimSpace(v) == "" || slices.Contains(paths, v) {
			return bad
		}
		paths = append(paths, v)
		return nil
	}
	path := func(name string, dest *string) {
		f.Func(name, "", func(v string) error {
			if *dest != "" || strings.TrimSpace(v) == "" || strings.HasPrefix(v, "-") {
				return bad
			}
			*dest = v
			return nil
		})
	}
	integer := func(name string, dest *int, maximum int) {
		f.Func(name, "", func(v string) error {
			n, e := strconv.Atoi(v)
			if *dest != 0 || e != nil || n < 1 || n > maximum {
				return bad
			}
			*dest = n
			return nil
		})
	}
	if args[0] == "monitor" {
		f.Func("dir", "", list)
		path("output", &out)
		integer("days", &days, 36500)
		integer("samples", &count, 4096)
		f.Func("interval", "", func(v string) error {
			d, e := time.ParseDuration(v)
			if e != nil || interval != 0 || d < time.Minute || d > 31*24*time.Hour {
				return bad
			}
			interval = d
			return nil
		})
		f.BoolFunc("load", "", func(s string) error {
			if load || s != "true" {
				return bad
			}
			load = true
			return nil
		})
	} else {
		f.Func("history", "", list)
		integer("months", &months, 60)
		path("offers", &offers)
	}
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, err
		}
		return nil, bad
	}
	if f.NArg() != 0 || len(paths) == 0 {
		return nil, bad
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if args[0] == "trend" {
		if months == 0 {
			months = 12
		}
		return nonNil(wish.History(ctx, paths, months, offers))
	}
	if count == 0 {
		count = 1
	}
	if days == 0 {
		days = 180
	}
	if count == 1 && interval != 0 {
		return nil, bad
	}
	if interval == 0 {
		interval = 24 * time.Hour
	}
	return nonNil(wish.Monitor(ctx, paths, days, out, count, interval, load))
}

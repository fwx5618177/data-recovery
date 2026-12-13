package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"data-recovery/internal/cloudpublish"
)

func publishCommand(args []string) (any, error) {
	const usage = "wish publish --part DIR --part DIR --part DIR --config targets.json --password-stdin [--state DIR [--abort-part 1|2|3]] [--approve DIGEST]"
	invalid := errors.New("参数无效，请使用 " + usage)
	f := flag.NewFlagSet("wish publish", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	var parts []string
	var config, approval, state string
	var abort int
	var password bool
	valid := func(v string) bool { return strings.TrimSpace(v) != "" && !strings.HasPrefix(v, "-") }
	f.Func("part", "", func(v string) error {
		if !valid(v) || len(parts) >= 3 || slices.Contains(parts, v) {
			return invalid
		}
		parts = append(parts, v)
		return nil
	})
	f.Func("config", "", func(v string) error {
		if !valid(v) || config != "" {
			return invalid
		}
		config = v
		return nil
	})
	f.Func("state", "", func(v string) error {
		if !valid(v) || state != "" {
			return invalid
		}
		state = v
		return nil
	})
	f.Func("abort-part", "", func(v string) error {
		if abort != 0 || len(v) != 1 || v[0] < '1' || v[0] > '3' {
			return invalid
		}
		abort = int(v[0] - '0')
		return nil
	})
	f.Func("approve", "", func(v string) error {
		if _, err := hex.DecodeString(v); err != nil || len(v) != 64 || v != strings.ToLower(v) || approval != "" {
			return invalid
		}
		approval = v
		return nil
	})
	f.BoolFunc("password-stdin", "", func(v string) error {
		if v != "true" || password {
			return invalid
		}
		password = true
		return nil
	})
	err := f.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil, err
	}
	if err != nil || f.NArg() != 0 || len(parts) != 3 || !password || config == "" || abort != 0 && state == "" {
		return nil, invalid
	}
	if info, e := os.Stdin.Stat(); e != nil || info.Mode()&os.ModeCharDevice != 0 {
		return nil, errors.New("请使用受保护的密码输入管道，不要直接在终端回显密码")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	pass, err := readWishPassword(ctx, os.Stdin)
	if err != nil {
		return nil, err
	}
	defer clear(pass)
	return nonNil(cloudpublish.RunWithState(ctx, parts, config, pass, approval, state, abort))
}

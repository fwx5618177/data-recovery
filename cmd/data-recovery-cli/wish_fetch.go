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

func fetchCommand(args []string) (any, error) {
	const usage = "wish fetch --receipt PUBLISH_RESULT.json --config webdav.json --output NEW_DIR [--number 1 --number 2] [--approve DIGEST --password-stdin]"
	invalid := errors.New("参数无效，请使用 " + usage)
	f := flag.NewFlagSet("wish fetch", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	var req cloudpublish.FetchRequest
	var password bool
	for name, ptr := range map[string]*string{"receipt": &req.Receipt, "config": &req.Config, "output": &req.Output, "approve": &req.Approval} {
		f.Func(name, "", func(v string) error {
			if *ptr != "" || strings.TrimSpace(v) == "" || strings.HasPrefix(v, "-") {
				return invalid
			}
			if name == "approve" {
				if _, err := hex.DecodeString(v); err != nil || len(v) != 64 || v != strings.ToLower(v) {
					return invalid
				}
			}
			*ptr = v
			return nil
		})
	}
	f.Func("number", "", func(v string) error {
		if len(v) != 1 || v[0] < '1' || v[0] > '3' {
			return invalid
		}
		n := int(v[0] - '0')
		if slices.Contains(req.Numbers, n) {
			return invalid
		}
		req.Numbers = append(req.Numbers, n)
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
	if err != nil || f.NArg() != 0 || req.Config == "" || req.Receipt == "" || req.Output == "" || len(req.Numbers) == 1 || password != (req.Approval != "") {
		return nil, invalid
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if password {
		if info, e := os.Stdin.Stat(); e != nil || info.Mode()&os.ModeCharDevice != 0 {
			return nil, errors.New("请使用受保护的密码输入管道，不要直接在终端回显密码")
		}
		req.Password, err = readWishPassword(ctx, os.Stdin)
		if err != nil {
			return nil, err
		}
		defer clear(req.Password)
	}
	return nonNil(cloudpublish.Fetch(ctx, req))
}

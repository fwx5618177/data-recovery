package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"data-recovery/internal/windowcapture"
)

// Every switch is unique and every value is explicit. No positional fallback.
func namedArgs(args []string, values string, switches string) (map[string]string, error) {
	allowed := func(s, k string) bool { return strings.Contains(" "+s+" ", " "+k+" ") }
	v := map[string]string{}
	for i := 0; i < len(args); i++ {
		key, ok := strings.CutPrefix(args[i], "--")
		if !ok || key == "" || strings.ContainsAny(key, " \t\n") || v[key] != "" {
			return nil, errors.New("选项须以 -- 开头且只能指定一次")
		}
		if allowed(switches, key) {
			v[key] = "true"
			continue
		}
		if !allowed(values, key) || i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || strings.TrimSpace(args[i+1]) == "" {
			return nil, errors.New("未知选项或缺少值，请查看 --help")
		}
		i++
		v[key] = args[i]
	}
	return v, nil
}

func parseCapture(args []string) (windowcapture.Request, string, error) {
	var r windowcapture.Request
	p, err := namedArgs(args, "tool pid count interval output import-output log wait-log-seconds exe-sha256 launch approve", "pdf final-frame")
	if err != nil {
		return r, "", err
	}
	r = windowcapture.Request{Tool: p["tool"], Output: p["output"], ImportOutput: p["import-output"], Log: p["log"], Expected: p["exe-sha256"], Launch: p["launch"], FinalFrame: p["final-frame"] != "", PDF: p["pdf"] != ""}
	if r.Launch == "" {
		r.Count = 1
		r.Interval = 30
	}
	for k, val := range map[string]*int{"pid": &r.ProcessID, "count": &r.Count, "interval": &r.Interval, "wait-log-seconds": &r.WaitLog} {
		if p[k] != "" {
			n, err := strconv.Atoi(p[k])
			if err != nil || n <= 0 || r.Launch != "" {
				return r, "", fmt.Errorf("不适用或无效的 --%s", k)
			}
			*val = n
		}
	}
	return r, p["approve"], nil
}

func captureCommand(args []string) (any, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) == 1 && args[0] == "--list-windows" {
		return windowcapture.ListWindows(ctx)
	}
	r, approval, err := parseCapture(args)
	if err != nil {
		return nil, err
	}
	op, err := windowcapture.Run(ctx, r, approval)
	if err != nil {
		return nil, err
	}
	return op, nil
}

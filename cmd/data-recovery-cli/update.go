package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	appcore "data-recovery/cmd/data-recovery"
	"data-recovery/internal/updater"
)

const cliProduct = "cli"

var updateNames = []string{"status", "check", "configure", "download", "verify", "apply", "upgrade", "auto", "rollback", "cancel", "flush"}

const updateUsage = `
自升级（只管理 CLI）
  update status
  update check
  update configure --yes [--channel stable|beta|canary] [--mode off|notify|download|silent|idle] [--interval 15..10080] [--telemetry=true|false]
  update download --yes [--version vX.Y.Z]
  update verify
  update apply --yes
  update upgrade --yes [--version vX.Y.Z]
  update auto --yes
  update rollback --yes
  update cancel --yes
  update flush --yes
`

func updateCommand(ctx context.Context, args []string, out, diagnostic io.Writer) int {
	if len(args) == 0 || !slices.Contains(updateNames, args[0]) {
		fmt.Fprint(diagnostic, updateUsage)
		return 2
	}
	action := args[0]
	fs := flag.NewFlagSet("update "+action, flag.ContinueOnError)
	fs.SetOutput(diagnostic)
	var yes bool
	review := !slices.Contains([]string{"status", "check", "verify"}, action)
	if review {
		fs.BoolVar(&yes, "yes", false, "确认操作")
	}
	var version, channel, mode string
	var interval int
	var telemetry bool
	if action == "configure" {
		fs.StringVar(&channel, "channel", "", "更新渠道")
		fs.StringVar(&mode, "mode", "", "自动更新模式")
		fs.IntVar(&interval, "interval", 360, "检查间隔（分钟）")
		fs.BoolVar(&telemetry, "telemetry", false, "允许发送匿名更新结果")
	}
	if action == "download" || action == "upgrade" {
		fs.StringVar(&version, "version", "", "锁定期望的渠道目标版本")
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || review && !yes || action == "configure" && fs.NFlag() < 2 {
		fmt.Fprint(diagnostic, updateUsage)
		return 2
	}
	if version != "" {
		if _, e := updater.CompareRelease(version, version); e != nil {
			fmt.Fprintln(diagnostic, "版本格式无效")
			return 2
		}
	}
	c := appcore.UpdateClient(cliProduct)
	run := func() (any, error) {
		switch action {
		case "status":
			return c.Status()
		case "configure":
			p, e := updater.Settings(cliProduct)
			if e != nil {
				return nil, e
			}
			fs.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "mode":
					p.Mode = mode
				case "channel":
					p.Channel = channel
				case "interval":
					p.IntervalMinutes = interval
				case "telemetry":
					p.Telemetry = telemetry
				}
			})
			if e = updater.SetSettings(cliProduct, p); e != nil {
				return nil, e
			}
			return c.Status()
		case "check":
			return c.Check(ctx)
		case "verify":
			p, e := updater.LoadPendingFor(cliProduct)
			if e != nil {
				return nil, e
			}
			if p == nil {
				return nil, updater.ErrNoUpdate
			}
			if e = updater.VerifyPending(*p); e != nil {
				return nil, e
			}
			return object{"verified": true, "version": p.Version, "sha256": p.SHA256, "sizeBytes": p.SizeBytes}, nil
		case "cancel":
			return object{"cancelled": true}, updater.Cancel(cliProduct)
		case "rollback":
			return object{"dispatched": true, "action": action}, c.Rollback(ctx)
		case "flush":
			return object{"completed": true}, c.Flush(ctx)
		case "apply":
			return object{"dispatched": true, "action": action}, c.Apply(ctx)
		case "auto":
			return runScheduledUpdate(ctx, c)
		case "download", "upgrade":
			p, e := c.Stage(ctx, version, nil)
			if e != nil {
				return nil, e
			}
			if action == "download" {
				return updater.Staged(cliProduct)
			}
			return object{"dispatched": true, "action": action, "version": p.Version}, c.Apply(ctx)
		default:
			return nil, errors.New("未知更新操作")
		}
	}
	result, e := run()
	if e != nil {
		fmt.Fprintln(diagnostic, e)
		if ctx.Err() != nil {
			return 130
		}
		return 1
	}
	if e = json.NewEncoder(out).Encode(result); e != nil {
		fmt.Fprintln(diagnostic, e)
		return 1
	}
	return 0
}

func runScheduledUpdate(ctx context.Context, c updater.Client) (any, error) {
	p, e := updater.Settings(cliProduct)
	if e != nil {
		return nil, e
	}
	if !p.Automatic() {
		return object{"reason": "disabled", "dispatched": false}, nil
	}
	r, e := c.Poll(ctx, time.Now())
	if e != nil {
		return nil, e
	}
	if r == nil {
		return object{"reason": "not_due", "dispatched": false}, nil
	}
	if _, e = c.DiscardStale(r); e != nil {
		return nil, e
	}
	if !r.HasUpdate || !p.Downloads() {
		return r, nil
	}
	if _, e = c.StageAutomatic(ctx, r.LatestVersion, nil); e != nil {
		return nil, e
	}
	if !p.Installs() {
		return updater.Staged(cliProduct)
	}
	return object{"dispatched": true, "version": r.LatestVersion}, c.ApplyAutomatic(ctx, false)
}

// Keep health probes isolated from task dispatch. Never replay the scan,
// recovery command or credentials which started a previous CLI process.
func handleInstaller() bool {
	handled, e := updater.RunHelper(cliProduct)
	if e == nil && updater.InHealthCheck() {
		handled = true
		if _, e = updater.Settings(cliProduct); e == nil {
			e = updater.ReportHealthy(cliProduct)
		}
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	return handled
}

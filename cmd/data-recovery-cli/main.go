// data-recovery-cli is the headless entry point. Machine-readable results go to
// stdout. Progress and diagnostics go to stderr.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"data-recovery/internal/logging"
)

const cliUsage = `data-recovery-cli — Open-source data recovery, headless mode.

Usage:
  data-recovery-cli drives
  data-recovery-cli smart <device> [--historical]
  data-recovery-cli surface --output NEW_DIR [--pdf] [--id HDD] [--serial S] [--block-kib 1024] [--limit-bytes N] [--timeout 10s] [--max-errors 16] <device|image> ...
  data-recovery-cli surface-report --output NEW_DIR [--pdf] <result.json> ...
  data-recovery-cli scan <device|image> [--mode quick|deep|full] [--forensic] [--output NEW_FILE] [--checkpoint NEW_DIR]
  data-recovery-cli scan-resume <checkpoint_dir> [--output NEW_FILE] [--checkpoint NEW_DIR]
  data-recovery-cli recover <report.json> --output <dir> [--filter "*.jpg,*.pdf"] [--by-exif-date] [--allow-same-disk]
  data-recovery-cli scan-and-recover <device|image> --output <dir> [--mode full] [--forensic] [--filter "*.jpg"] [--by-exif-date] [--allow-same-disk]
  data-recovery-cli clone <device|image> --output NEW_IMAGE [--chunk-kib 4096] [--max-bad-percent 10]
  data-recovery-cli bitlocker-detect <device|image> [--deep]
  data-recovery-cli usn-list <ntfs_volume|image> [--max-bytes 67108864]
  data-recovery-cli help

  surface 做只读读测。scan 查找可恢复文件，scan-resume 仅从未完成的文件扫描断点继续。
  recover 需要源路径和指纹与本版本报告一致。不提供 --filter 会选择所有文件。
  --allow-same-disk 会跳过同盘保护，可能覆盖待恢复数据。
  文件命令退出码 0 成功，1 异常或部分完成，2 参数错误，3 无匹配，130 取消。详见 docs/recovery/CLI-RECOVERY.md。
`

func main() {
	if handleInstaller() {
		return
	}
	logging.L()
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, cliUsage, extraUsage())
		os.Exit(2)
	}
	command, args := os.Args[1], os.Args[2:]
	if usage, ok := commandHelp(command, args); ok {
		fmt.Print(usage)
		return
	}
	switch command {
	case "update":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := updateCommand(ctx, args, os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	case "drives", "smart", "surface", "surface-report":
		os.Exit(diagnosticCommand(command, args))
	case "scan", "scan-resume", "recover", "scan-and-recover", "bitlocker-detect", "usn-list", "clone":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := fileCommand(ctx, command, args, os.Stdout)
		stop()
		os.Exit(code)
	case "help", "-h", "--help":
		fmt.Print(cliUsage, extraUsage())
	default:
		if runExtraCommand(command, args) {
			return
		}
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s%s", command, cliUsage, extraUsage())
		os.Exit(2)
	}
}

func dieIf(err error, format string, args ...any) {
	if err != nil {
		fmt.Fprintf(os.Stderr, format+": %v\n", append(args, err)...)
		os.Exit(1)
	}
}

var errNoMatch = errors.New("没有匹配的文件，未执行恢复")
var errPartial = errors.New("任务未完整成功，请检查记录")

// Return exactly one JSON value even when a command fails. The wrapper holds
// summary fields only. Potentially large per-file results stay on disk.
func fileCommand(ctx context.Context, command string, args []string, out io.Writer) int {
	result := map[string]any{"schema": "data-recovery.file/v1", "command": command}
	opt, err := parseFileOptions(command, args)
	code, status := 0, "complete"
	switch {
	case err != nil:
		code, status = 2, "invalid"
	case ctx.Err() != nil:
		err = ctx.Err()
	case command == "clone" || command == "bitlocker-detect" || command == "usn-list":
		err = inspectSource(ctx, opt, result)
	default:
		err = scanOrRecover(ctx, opt, result)
	}
	if err != nil {
		switch {
		case code == 2:
		case ctx.Err() != nil || errors.Is(err, context.Canceled):
			code, status = 130, "cancelled"
		case errors.Is(err, errNoMatch):
			code, status = 3, "no_match"
		case errors.Is(err, errPartial):
			code, status = 1, "partial"
		default:
			code, status = 1, "failed"
		}
		result["error"] = err.Error()
		fmt.Fprintln(os.Stderr, err)
	}
	result["status"], result["exitCode"] = status, code
	if err := json.NewEncoder(out).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

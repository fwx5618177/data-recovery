package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"

	"data-recovery/internal/recovery"
	"data-recovery/internal/session"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/types"
)

const filesUsage = `
  files report --report FILE [--offset N] [--limit N]
  files session --checkpoint DIR [--offset N] [--limit N]
  files preview (--report FILE | --checkpoint DIR) --source SOURCE --id ID [--max-bytes N | --thumbnail]
  files timeline --report FILE --output NEW_FILE [--format json|mactime]
  files dfxml --report FILE --output NEW_FILE
  files recovery-report --manifest FILE [--offset N] [--limit N] [--report FILE --output NEW_CSV]
  files retry --report FILE --source SOURCE --manifest FILE --receipt DIGEST --output NEW_DIR [--include-skipped] [--approve DIGEST]
`

var filesNames = []string{"report", "session", "preview", "timeline", "dfxml", "recovery-report", "retry"}

func filesCommand(args []string) (any, error) {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(os.Stderr, filesUsage)
		if len(args) == 0 {
			return nil, errors.New("缺少 files 子命令")
		}
		return nil, flag.ErrHelp
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return runFiles(ctx, args)
}

func fileNumber(p map[string]string, name string, def, lo, hi int) (int, error) {
	if p[name] == "" {
		return def, nil
	}
	n, err := strconv.Atoi(p[name])
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("--%s 范围应为 %d 至 %d", name, lo, hi)
	}
	return n, nil
}

func runFiles(ctx context.Context, args []string) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(args) == 0 || !slices.Contains(filesNames, args[0]) {
		return nil, errors.New("未知 files 子命令")
	}
	action := args[0]
	var values, switches string
	switch action {
	case "report":
		values = "report offset limit"
	case "session":
		values = "checkpoint offset limit"
	case "preview":
		values = "source report checkpoint id max-bytes"
		switches = "thumbnail"
	case "timeline":
		values = "report output format"
	case "dfxml":
		values = "report output"
	case "recovery-report":
		values = "manifest report output offset limit"
	case "retry":
		values = "report source manifest receipt output approve"
		switches = "include-skipped"
	}
	p, err := namedArgs(args[1:], values, switches)
	if err != nil {
		return nil, err
	}
	invalid := errors.New("请按 files --help 指定来源、报告、清单与目标位置")
	if action != "recovery-report" && (p["report"] == "") == (p["checkpoint"] == "") ||
		action == "preview" && (p["source"] == "" || p["id"] == "") ||
		(action == "timeline" || action == "dfxml" || action == "retry") && p["output"] == "" ||
		action == "recovery-report" && (p["manifest"] == "" || (p["report"] == "") != (p["output"] == "")) ||
		action == "retry" && (p["manifest"] == "" || p["source"] == "" || p["receipt"] == "") ||
		p["format"] != "" && p["format"] != "json" && p["format"] != "mactime" {
		return nil, invalid
	}
	offset, err := fileNumber(p, "offset", 0, 0, 1<<30)
	if err != nil {
		return nil, err
	}
	limit, err := fileNumber(p, "limit", 100, 1, 1000)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"schema": "data-recovery.files/v1", "action": action, "status": "complete"}
	if action == "recovery-report" {
		return recoveryReport(ctx, p, offset, limit, out)
	}
	var snap *session.Snapshot
	if p["checkpoint"] != "" {
		snap, err = checkpointView(ctx, p["checkpoint"])
		if err != nil {
			return nil, err
		}
		out["savedAt"], out["completed"], out["progress"] = snap.SavedAt, snap.Completed, snap.Progress
		out["carverResumeOffset"] = snap.CarverResumeOffset
		out["resumable"] = !snap.Completed && len(snap.SourceFingerprint) == 64
	} else {
		d, err := targetrecovery.ReadReportDetails(ctx, p["report"])
		if err != nil {
			return nil, err
		}
		snap = d.Snapshot
		out["reportSHA256"] = d.SHA256
		if action == "report" {
			out["diagnostics"], out["stats"] = d.Diagnostics, d.Metrics.Stats
			out["skippedBytes"], out["zeroFilledBytes"] = d.Metrics.SkippedBytes, d.Metrics.ZeroFilledBytes
			out["gaps"], out["duration"], out["totalScanned"] = d.Metrics.Gaps, d.Metrics.Duration, d.Metrics.TotalScanned
		}
	}
	out["drivePath"], out["sourceFingerprint"], out["mode"], out["filesFound"] = snap.DrivePath, snap.SourceFingerprint, snap.Mode, len(snap.Files)
	switch action {
	case "report", "session":
		filePage(out, snap.Files, offset, limit)
		return out, nil
	case "timeline", "dfxml":
		return exportScanned(ctx, action, p, snap, out)
	case "preview":
		return readFilePrefix(ctx, p, snap, out)
	default:
		return retryRecovery(ctx, p, snap, out)
	}
}

func filePage[T any](out map[string]any, items []T, offset, limit int) {
	start := min(offset, len(items))
	end := min(start+limit, len(items))
	out["offset"], out["total"], out["hasMore"] = start, len(items), end < len(items)
	out["files"] = append([]T{}, items[start:end]...)
}

func readFilePrefix(ctx context.Context, p map[string]string, s *session.Snapshot, out map[string]any) (any, error) {
	limit, err := fileNumber(p, "max-bytes", 64<<10, 1, 8<<20)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(s.Files, func(f *types.RecoveredFile) bool { return f.ID == p["id"] })
	if i < 0 || s.Files[i].Source == "ntfs-usn-hint" {
		return nil, errors.New("未找到可预览的文件 ID")
	}
	if err = targetrecovery.MatchSource(p["source"], s.DrivePath); err != nil {
		return nil, err
	}
	selected := s.Files[i]
	s.Files = []*types.RecoveredFile{selected}
	engine := recovery.NewEngine()
	defer engine.Shutdown()
	if err = engine.RestoreSelection(ctx, s); err != nil {
		return nil, err
	}
	if p["thumbnail"] != "" {
		if p["max-bytes"] != "" {
			return nil, errors.New("缩略图与原始字节预览不能同时指定")
		}
		thumb, err := engine.PreviewImage(selected.ID)
		if err != nil {
			return nil, err
		}
		if thumb.Method != "" {
			out["method"] = thumb.Method
		}
		out["id"], out["mime"], out["base64"], out["embedded"] = selected.ID, "image/jpeg", base64.StdEncoding.EncodeToString(thumb.JPEG), thumb.Embedded
		return out, ctx.Err()
	}
	b, err := engine.ReadFilePreview(selected.ID, limit)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	out["id"], out["size"], out["bytes"], out["truncated"] = selected.ID, selected.Size, len(b), int64(len(b)) < selected.Size
	out["prefixSHA256"], out["base64"] = fmt.Sprintf("%x", sha256.Sum256(b)), base64.StdEncoding.EncodeToString(b)
	return out, nil
}

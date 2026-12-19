package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"data-recovery/internal/importcli"
	"data-recovery/internal/surface"
)

var gradeLevels = []string{"A", "B", "C", "D", "F", "UNKNOWN"}

func extraUsage() string {
	return `
只读验盘与任务管理
  surface --output NEW_DIR [--mode quick|full|random|deep] [--passes 1..5] [--jobs 1..8]
          [--serial SN ...] [--require-smart] [--smart-interval 1m] [--policy FILE] [--pdf] SOURCE ...
  surface --resume-from PROGRESS_JSON --output NEW_DIR [--pdf] SOURCE
  surface --resume-batch ORIGINAL_DIR --output NEW_DIR [--serial SN ...] [--pdf] SOURCE ...
  surface-capture --list-windows
  surface-capture --tool HDTune|Victoria --pid PID --output NEW_DIR --import-output NEW_DIR [--count 1..64] [--interval 1..3600] [--log FILE [--wait-log-seconds 2..86400 [--final-frame]]] [--pdf] [--exe-sha256 HEX] [--approve DIGEST]
  surface-capture --tool HDTune|Victoria --launch EXE --exe-sha256 HEX [--approve DIGEST]
  surface-hdtune --exe HDTunePro.exe --exe-sha256 HEX --drive VENDOR_INDEX --physical-drive WINDOWS_INDEX --serial SN --output NEW_DIR [--quick] [--count 1..64] [--interval 1..3600] [--wait-log-seconds 6..86400] [--pdf] [--approve DIGEST]
  surface-log-check [--format auto|hdtune|victoria] FILE
  surface-verify [--sha256 HEX] [--capture DIR --receipt-sha256 HEX] IMPORT_DIR
  surface-audit [--sha256 DIGEST] NATIVE_BATCH_DIR
  surface-import --output NEW_DIR [--attach SCREENSHOT_NO=REPORT_NO ...] [--format auto|hdtune|victoria] [--native RESULT_JSON ...] [--pdf] REPORT_FILE ...
  surface-report --output NEW_DIR [--pdf] RESULT_JSON ...
  grade [--policy FILE] RESULT_JSON ...
  grade-calibrate [--candidate POLICY_JSON ...] LABELS_CSV
  compare [--policy FILE] RESULT_JSON RESULT_JSON ...
  task-start <与 surface 相同的参数>
  task-wait --id ID [--timeout 12h] BATCH_DIR
  task-status | task-pause | task-resume | task-cancel BATCH_DIR
  task-list PARENT_DIR
  mcp --root REPORT_DIR [--inventory DIR ...] [--allow-load] [--offers QUOTES_JSON] [--catalog RELATIVE_REPORT] [--source ALLOWED_PATH ...] [--offline-source COMPLETED_IMAGE ...]
  evidence MANIFEST_JSON
  evidence-verify EVIDENCE_DIR
  capabilities
` + updateUsage + localUsage + filesUsage + wishUsage + `离线文档目录见 docs/README.md。特殊来源的 --session 会话协议见 docs/reference/CLI-COVERAGE.md。
存储助手见 docs/storage/WISH.md。读测与截图见 docs/diagnostics/DISK-SURFACE.md 和 docs/diagnostics/DISK-CAPTURE.md。
读测完成与验收结论是独立字段。
`
}

func strictJSON(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("无效的 JSON 尾部")
	}
	return nil
}

func loadPolicy(path string, p *surface.Policy) error {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return errors.New("定级规则须为不超过 4 KiB 的普通文件")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !validRPCObject(b) {
		return errors.New("分级规则必须是无重复字段的 JSON 对象")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	for key, value := range fields {
		if bytes.Equal(value, []byte("null")) {
			return fmt.Errorf("定级规则 %s 不能为空", key)
		}
	}
	if err = strictJSON(b, p); err != nil {
		return err
	}
	return p.Validate()
}

type verdict struct {
	ID         string              `json:"id"`
	Source     string              `json:"source"`
	Status     string              `json:"status"`
	Grade      *surface.Assessment `json:"grade"`
	Metrics    surface.Round       `json:"metrics"`
	SlowDelta  int64               `json:"slowDelta"`
	ErrorDelta int64               `json:"errorDelta"`
	SpeedDelta float64             `json:"speedDeltaMBps"`
}

func gradeFiles(args []string, compare bool) (any, error) {
	f := flag.NewFlagSet("grade", flag.ContinueOnError)
	policy := f.String("policy", "", "自定义定级规则")
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() < 1 || compare && f.NArg() < 2 {
		return nil, errors.New("缺少 result.json，比较至少需要两份结果")
	}
	var p surface.Policy
	if *policy != "" {
		if err := loadPolicy(*policy, &p); err != nil {
			return nil, err
		}
	}
	var base *surface.Result
	var out []verdict
	for _, path := range f.Args() {
		r, err := surface.Load(path)
		if err != nil {
			return nil, err
		}
		if *policy != "" {
			r.Options.Policy = p
		}
		if base == nil {
			base = r
		}
		v := verdict{ID: r.ID, Source: r.Source, Status: r.Status, Grade: r.Assess(), Metrics: r.Round()}
		if compare {
			if base.Attempted == 0 || base.Attempted != r.Attempted || base.IsDevice != r.IsDevice || base.Fingerprint == "" || base.Fingerprint != r.Fingerprint || base.Size != r.Size || base.Planned != r.Planned || base.Options.BlockBytes != r.Options.BlockBytes || base.Options.Mode != r.Options.Mode {
				return nil, errors.New("来源身份或测量范围、块大小、模式不一致，无法比较")
			}
			v.SlowDelta, v.ErrorDelta, v.SpeedDelta = v.Metrics.Slow-base.Bins[4], r.Errors-base.Errors, v.Metrics.Speed-base.Round().Speed
		}
		out = append(out, v)
	}
	return out, nil
}

func runExtraCommand(command string, args []string) bool {
	var value any
	var err error
	switch command {
	case "wish":
		value, err = wishCommand(args)
	case "files":
		value, err = filesCommand(args)
	case "local":
		value, err = localCommand(args)
	case "surface-hdtune":
		value, err = hdTuneCommand(args)
	case "surface-capture":
		value, err = captureCommand(args)
	case "surface-audit":
		value, err = surfaceAuditCommand(args)
	case "surface-log-check":
		value, err = importcli.LogCheck(args)
	case "surface-verify":
		value, err = verifyImportCommand(args)
	case "surface-import":
		value, err = importCommand(args)
	case "evidence", "evidence-verify":
		value, err = evidenceCommand(command, args)
	case "mcp":
		err = serveMCP(args, os.Stdin, os.Stdout)
		if err == nil {
			return true
		}
	case "grade-calibrate":
		value, err = calibrate(args)
	case "grade", "compare":
		value, err = gradeFiles(args, command == "compare")
	case "task-wait":
		value, err = waitCommand(args)
	case "task-start":
		value, err = launch(args)
	case "task-status", "task-list", "task-pause", "task-resume", "task-cancel":
		if len(args) != 1 {
			err = errors.New("需要一个任务目录")
		} else {
			value, err = controlTask(command, args[0])
		}
	case "capabilities":
		if len(args) != 0 {
			err = errors.New("capabilities 无参数")
		}
		if err == nil {
			value = cliCapabilities()
		}
	default:
		return false
	}
	if errors.Is(err, flag.ErrHelp) {
		return true
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, context.Canceled) && command != "mcp" {
			_ = json.NewEncoder(os.Stdout).Encode(object{"status": "cancelled", "command": command, "error": err.Error()})
			os.Exit(130)
		}
		if command != "mcp" {
			if value != nil {
				_ = json.NewEncoder(os.Stdout).Encode(value)
				os.Exit(1)
			}
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "failed", "command": command, "error": err.Error()})
		}
		os.Exit(2)
	}
	dieIf(json.NewEncoder(os.Stdout).Encode(value), "encode")
	return true
}

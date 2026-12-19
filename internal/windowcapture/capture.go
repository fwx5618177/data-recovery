// Package windowcapture runs the reviewed Windows capture workflow.
// Paths and PIDs are individual arguments. No shell expression is accepted.
package windowcapture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"data-recovery/internal/surfaceimport"
)

// Window is a selection hint only. Preview resolves and verifies the process
// again before the single-use capture approval can be issued.
type Window struct {
	Tool       string `json:"tool"`
	ProcessID  int    `json:"processId"`
	Title      string `json:"title"`
	StartedUTC string `json:"startedUTC"`
}

func ListWindows(ctx context.Context) ([]Window, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := invoke(ctx, []string{"-ListWindows", "-Json", "-PreviewOnly"}, false)
	if err != nil {
		return nil, err
	}
	return decodeWindows(raw)
}

func decodeWindows(raw []byte) ([]Window, error) {
	var result []Window
	invalid := errors.New("无法识别检测窗口，请刷新后重试")
	if json.Unmarshal(raw, &result) != nil || result == nil {
		return nil, invalid
	}
	seen := make(map[int]bool)
	for _, win := range result {
		if win.Tool != "HDTune" && win.Tool != "Victoria" || win.ProcessID <= 0 || win.ProcessID > 2147483647 || seen[win.ProcessID] || strings.TrimSpace(win.Title) == "" || win.StartedUTC == "" {
			return nil, invalid
		}
		seen[win.ProcessID] = true
	}
	return result, nil
}

type Request struct {
	Tool         string `json:"tool"`
	ProcessID    int    `json:"processId"`
	Output       string `json:"output"`
	ImportOutput string `json:"importOutput"`
	Count        int    `json:"count"`
	Interval     int    `json:"intervalSeconds"`
	WaitLog      int    `json:"waitLogSeconds"`
	FinalFrame   bool   `json:"finalFrame"`
	ownedSerial  string
	Log          string `json:"log"`
	PDF          bool   `json:"pdf"`
	Expected     string `json:"expectedExeSHA256"`
	Launch       string `json:"launch"`
}
type Operation struct {
	LogSHA256 string         `json:"logSHA256,omitempty"`
	Schema    string         `json:"schema"`
	Status    string         `json:"status"`
	Action    string         `json:"action"`
	Approval  string         `json:"approval"`
	Plan      map[string]any `json:"plan"`
	Result    *struct {
		LogCoverage string `json:"logCoverage,omitempty"`
		Count       int    `json:"count,omitempty"`
		PID         int    `json:"processId,omitempty"`
		ExeHash     string `json:"executableSHA256,omitempty"`
		CaptureHash string `json:"captureIndexSHA256,omitempty"`
		Import      *struct {
			Receipt string `json:"receiptSHA256"`
			Index   string `json:"indexSHA256"`
			Files   int    `json:"checkedFiles"`
		} `json:"import,omitempty"`
	} `json:"result,omitempty"`
}

func digest(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == sha256.Size*2
}
func absolute(p string) bool {
	return filepath.IsAbs(p) && !strings.ContainsAny(p, "\x00\r\n\"") && !strings.HasPrefix(p, `\\`) && !strings.HasPrefix(p, "//")
}
func (r Request) arguments(approval, exe, hash string) ([]string, error) {
	if r.Tool != "HDTune" && r.Tool != "Victoria" {
		return nil, errors.New("只支持 HDTune 或 Victoria")
	}
	args := []string{"-Json", "-Tool", r.Tool}
	if approval == "" {
		args = append(args, "-PreviewOnly")
	} else if digest(approval) {
		args = append(args, "-Approve", approval)
	} else {
		return nil, errors.New("需提供预览的完整审批摘要")
	}
	if r.Expected != "" {
		if !digest(r.Expected) {
			return nil, errors.New("无效的软件 SHA-256")
		}
		args = append(args, "-ExpectedExeSHA256", r.Expected)
	}
	if r.WaitLog != 0 && (r.Log == "" || r.WaitLog < 2 || r.WaitLog > 86400) {
		return nil, errors.New("等待新日志需提供日志路径和 2–86400 秒超时")
	}
	if r.FinalFrame {
		if r.WaitLog == 0 {
			return nil, errors.New("日志就绪时截图需同时指定等待新日志")
		}
		args = append(args, "-FinalFrame")
	}
	if r.ownedSerial != "" {
		if !r.FinalFrame || r.Tool != "HDTune" || r.Expected == "" {
			return nil, errors.New("缺少 HD Tune 受控任务参数")
		}
		args = append(args, "-OwnedExport", "-ExpectedSerial", r.ownedSerial)
	}
	if r.Launch != "" {
		if !absolute(r.Launch) || !strings.EqualFold(filepath.Ext(r.Launch), ".exe") || r.Expected == "" || r.ProcessID != 0 || r.Output != "" || r.ImportOutput != "" || r.Log != "" || r.Count != 0 || r.Interval != 0 || r.PDF {
			return nil, errors.New("单独启动需给出软件 EXE 绝对路径和预期 SHA-256，不可同时采集")
		}
		return append(args, "-LaunchOnly", "-Executable", r.Launch), nil
	}
	if r.ProcessID < 1 || r.ProcessID > 2147483647 || r.Count < 1 || r.Count > 64 || r.Interval < 1 || r.Interval > 3600 || (r.Count-1)*r.Interval > 86400 {
		return nil, errors.New("请检查窗口进程 ID、张数 (1–64) 和间隔 (1–3600 秒，总计至多一天)")
	}
	if !absolute(r.Output) || !absolute(r.ImportOutput) || strings.EqualFold(filepath.Clean(r.Output), filepath.Clean(r.ImportOutput)) || r.Log != "" && !absolute(r.Log) {
		return nil, errors.New("截图、报告需两个不同的新目录。路径请使用本地绝对路径")
	}
	args = append(args, "-ProcessId", strconv.Itoa(r.ProcessID), "-Output", r.Output, "-Count", strconv.Itoa(r.Count), "-IntervalSeconds", strconv.Itoa(r.Interval), "-ImportCLI", exe, "-ExpectedCliSHA256", hash, "-ImportOutput", r.ImportOutput)
	if r.Log != "" {
		args = append(args, "-Log", r.Log)
		if r.WaitLog != 0 {
			args = append(args, "-WaitLogSeconds", strconv.Itoa(r.WaitLog))
		}
	}
	if r.PDF {
		args = append(args, "-PDF")
	}
	return args, nil
}

func (r Request) decode(b []byte, approval string) (*Operation, error) {
	var op Operation
	err := errors.New("采集助手未返回与请求一致的完整核验凭证")
	if json.Unmarshal(b, &op) != nil || op.Schema != "data-recovery.capture-operation/v1" || op.Plan == nil || !digest(op.Approval) || op.Action != "capture" && r.Launch == "" || op.Action != "launch" && r.Launch != "" {
		return nil, err
	}
	if approval == "" {
		if op.Status != "preview" || op.Result != nil {
			return nil, err
		}
	} else {
		v := op.Result
		if !strings.EqualFold(op.Approval, approval) || v == nil {
			return nil, err
		}
		if r.Launch != "" {
			if op.Status != "started" || v.PID <= 0 || !strings.EqualFold(v.ExeHash, r.Expected) {
				return nil, err
			}
		} else if op.Status != "captured" || v.Count != r.Count || !digest(v.CaptureHash) || v.Import == nil || !digest(v.Import.Index) || !digest(v.Import.Receipt) || v.Import.Files < r.Count {
			return nil, err
		}
	}
	return &op, nil
}

func Run(ctx context.Context, r Request, approval string) (*Operation, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(exe)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return nil, err
	}
	args, err := r.arguments(approval, exe, hex.EncodeToString(h.Sum(nil)))
	if err != nil {
		return nil, err
	}
	budget := time.Minute
	if approval != "" && r.Launch == "" {
		// Allow up to 30 seconds per render and 5 minutes per CLI child.
		budget += time.Duration((r.Count-1)*r.Interval+r.WaitLog+30*r.Count)*time.Second + 10*time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	b, err := invoke(ctx, args, r.Launch != "")
	if err != nil {
		return nil, fmt.Errorf("窗口采集助手: %w", err)
	}
	op, err := r.decode(b, approval)
	if err != nil {
		return nil, err
	}
	if op.Status == "captured" {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		v, err := surfaceimport.VerifyCapture(r.ImportOutput, op.Result.Import.Index, r.Output, op.Result.Import.Receipt)
		if err != nil {
			return nil, err
		}
		op.LogSHA256 = v.CaptureLogSHA256
		if !v.CaptureVerified || v.CaptureSHA256 != op.Result.CaptureHash {
			return nil, errors.New("截图索引与导入回执不一致")
		}
	}
	return op, nil
}

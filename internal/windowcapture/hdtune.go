package windowcapture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"data-recovery/internal/disk"
	"data-recovery/internal/safefile"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/surfaceimport"
	"golang.org/x/text/encoding/unicode"
)

// HD Tune Pro 6.00 manual, pp. 39-40 (shipped with 6.10). Drive is the
// vendor's ordinal. It is NEVER inferred from the Windows drive number.
type HDTuneRequest struct {
	Executable string `json:"executable"`
	SHA256     string `json:"executableSHA256"`
	Serial     string `json:"serial"`
	Drive      int    `json:"vendorDrive"`
	Physical   int    `json:"physicalDrive"`
	Output     string `json:"output"`
	Quick      bool   `json:"quickScan"`
	Count      int    `json:"captureCount"`
	Interval   int    `json:"intervalSeconds"`
	Wait       int    `json:"waitLogSeconds"`
	PDF        bool   `json:"pdf"`
}

type hdPlan struct {
	HDTuneRequest
	Binding    string         `json:"parentBinding"`
	Identity   map[string]any `json:"identity"`
	Probe      []string       `json:"probeArguments"`
	Scan       []string       `json:"scanArguments"`
	Capture    string         `json:"captures"`
	Report     string         `json:"report"`
	FinalFrame bool           `json:"finalFrame"`
}

type HDTuneResult struct {
	Schema      string     `json:"schema"`
	Status      string     `json:"status"`
	Plan        hdPlan     `json:"plan"`
	Approval    string     `json:"approval"`
	ProbeSHA256 string     `json:"probeSHA256,omitempty"`
	PID         int        `json:"processId,omitempty"`
	Capture     *Operation `json:"capture,omitempty"`
	LogSHA256   string     `json:"logSHA256,omitempty"`
	Error       string     `json:"error,omitempty"`
}

var (
	hdSerial  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._+-]{1,127}$`)
	hdVersion = regexp.MustCompile(`^6\.(?:00?|10)(?:\.0){0,2}$`)
	hdHeader  = regexp.MustCompile(`(?i)^HD\s*Tune\s*Pro(?: [0-9.]+)?\s*[:：]`)
	hdField   = regexp.MustCompile(`(?i)^(?:serial(?:\s*number|\s*no\.?)?|s/n|sn|序列号)\s*[:：=]\s*(.*)$`)
)

func (r HDTuneRequest) valid() error {
	if !absolute(r.Executable) || !strings.EqualFold(filepath.Base(r.Executable), "HDTunePro.exe") || !digest(r.SHA256) || !absolute(r.Output) || filepath.Clean(r.Output) != r.Output {
		return errors.New("需本地 HDTunePro.exe 绝对路径、可信 SHA-256 和全新本地目录绝对路径")
	}
	if r.Physical < 0 || r.Physical > 65535 || r.Drive < 0 || r.Drive > 65535 || !hdSerial.MatchString(r.Serial) || !disk.ValidSerial(r.Serial) {
		return errors.New("请分别核对 Windows 物理盘号、HD Tune 设备序号和预期硬盘序列号")
	}
	if r.Count < 1 || r.Count > 64 || r.Interval < 1 || r.Interval > 3600 || r.Wait < 6 || r.Wait > 86400 || (r.Count-1)*r.Interval > 86400 {
		return errors.New("需要 1–64 张截图、1–3600 秒间隔及 6–86400 秒等待时限，截图间隔总计至多一天")
	}
	return nil
}

func (r HDTuneRequest) preview(identity map[string]any, binding string) (*HDTuneResult, error) {
	if err := r.valid(); err != nil {
		return nil, err
	}
	version, _ := identity["fileVersion"].(string)
	hash, _ := identity["executableSHA256"].(string)
	path, _ := identity["executable"].(string)
	if binding == "" || !hdVersion.MatchString(version) || !strings.EqualFold(hash, r.SHA256) || !strings.EqualFold(path, r.Executable) || identity["tool"] != "HDTune" {
		return nil, errors.New("未确认 HD Tune Pro 6.00/6.10 的版本、程序路径或摘要，请改用已有窗口采集")
	}
	drive := "/DRIVE:" + strconv.Itoa(r.Drive)
	dir := r.Output
	plan := hdPlan{HDTuneRequest: r, Binding: binding, Identity: identity,
		Probe:   []string{drive, "/FUNCTION:Info", "/LOG:" + filepath.Join(dir, "device-info.txt"), "/QUIT"},
		Scan:    []string{drive, "/FUNCTION:ErrorScan"},
		Capture: filepath.Join(dir, "captures"), Report: filepath.Join(dir, "report"), FinalFrame: true}
	if r.Quick {
		plan.Scan = append(plan.Scan, "/QUICKSCAN")
	}
	plan.Scan = append(plan.Scan, "/LOG:"+filepath.Join(dir, "error-scan.txt"), "/START")
	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	return &HDTuneResult{Schema: "data-recovery.hdtune/v1", Status: "preview", Plan: plan, Approval: fmt.Sprintf("%x", sha256.Sum256(raw))}, nil
}

// Info is solely a precondition for Error Scan. Do not turn it into a
// diagnostic result. Reject missing, duplicate, placeholder or ambiguous IDs.
func checkHDInfo(raw []byte, serial string) error {
	mismatch := errors.New("HD Tune Info 未报告唯一匹配的序列号，停止启动检测")
	if len(raw) == 0 || len(raw) > 1<<20 || !disk.ValidSerial(serial) {
		return mismatch
	}
	if bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}) {
		var err error
		raw, err = unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Bytes(raw)
		if err != nil {
			return mismatch
		}
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return mismatch
	}
	lines := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if !hdHeader.MatchString(lines) {
		return mismatch
	}
	seen := false
	for l := range strings.Lines(lines) {
		line := strings.TrimSpace(l)
		if fields := hdField.FindStringSubmatch(line); fields != nil {
			if seen || fields[1] != serial {
				return mismatch
			}
			seen = true
		}
	}
	if !seen {
		return mismatch
	}
	return nil
}

// Windows-specific code holds the executable and output paths, starts only
// the fixed two commands and reports the PID of the newly created process.
type hdHost interface {
	checkDisk(context.Context) error
	lockOutput(*os.Root) error
	probe(context.Context, []string) error
	start([]string) (int, <-chan struct{}, error)
	capture(context.Context, Request, string) (*Operation, error)
}

func (job *HDTuneResult) execute(ctx context.Context, approval string, host hdHost) error {
	rebuilt, rebuildErr := job.Plan.HDTuneRequest.preview(job.Plan.Identity, job.Plan.Binding)
	if rebuildErr != nil || job.Status != "preview" || approval == "" || approval != job.Approval || rebuilt.Approval != approval || !reflect.DeepEqual(job.Plan, rebuilt.Plan) {
		return errors.New("HD Tune 检测参数与审核计划不符")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	job.Status = "running"
	p := job.Plan
	if err := host.checkDisk(ctx); err != nil {
		return err
	}
	root, err := storageplan.CreateDestination(p.Output, p.Binding)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = host.lockOutput(root); err != nil {
		return err
	}
	if err = host.probe(ctx, p.Probe); err != nil {
		return fmt.Errorf("执行 HD Tune Info 失败: %w", err)
	}
	info, err := safefile.Read(filepath.Join(p.Output, "device-info.txt"), 1<<20)
	if err != nil {
		return fmt.Errorf("读取 HD Tune Info 失败: %w", err)
	}
	job.ProbeSHA256 = fmt.Sprintf("%x", sha256.Sum256(info))
	if err = checkHDInfo(info, p.Serial); err != nil {
		return err
	}
	if err = host.checkDisk(ctx); err != nil {
		return err
	}
	for _, name := range []string{"error-scan.txt", "captures", "report"} {
		if _, e := root.Lstat(name); !os.IsNotExist(e) {
			return errors.New("检测输出已被占用")
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	pid, exited, err := host.start(p.Scan)
	if err != nil {
		return err
	}
	job.PID = pid
	// Never follow hand-off to a different process or a reused PID.
	alive := func() error {
		select {
		case <-exited:
			return errors.New("HD Tune 进程已退出，请核对原件")
		default:
			return ctx.Err()
		}
	}
	if err = alive(); err != nil {
		return err
	}
	live, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		select {
		case <-live.Done():
		case <-exited:
			stop()
		}
	}()
	req := Request{Tool: "HDTune", Expected: p.SHA256, ProcessID: pid, Output: p.Capture, ImportOutput: p.Report,
		Count: p.Count, Interval: p.Interval, Log: filepath.Join(p.Output, "error-scan.txt"), WaitLog: p.Wait,
		FinalFrame: true, ownedSerial: p.Serial, PDF: p.PDF}
	op, err := waitHDWindow(live, req, host)
	if err != nil {
		return err
	}
	// The parent approval specifically covers only this newly launched PID,
	// this executable, its private output and the requested capture schedule.
	if err = alive(); err != nil {
		return err
	}
	windowPath, _ := op.Plan["executable"].(string)
	if !strings.EqualFold(windowPath, p.Executable) || op.Plan["expectedSerial"] != p.Serial || op.Plan["ownedExport"] != true || op.Plan["finalFrame"] != true {
		return errors.New("HD Tune 进程、最终截图或导出计划发生变化")
	}
	job.Capture, err = host.capture(live, req, op.Approval)
	if err != nil {
		return err
	}
	if alive() != nil {
		return errors.New("HD Tune 已退出或采集已取消，请核对原件")
	}
	if err = host.checkDisk(ctx); err != nil {
		return err
	}
	check, err := surfaceimport.CheckLog(req.Log, "hdtune")
	if err != nil {
		return err
	}
	if job.Capture == nil || job.Capture.LogSHA256 != check.SHA256 || check.External.Damaged == nil || check.External.Serial != "" && check.External.Serial != p.Serial || check.Coverage == "incomplete" || check.Coverage == "conflict" {
		return errors.New("未获得一致的 HD Tune 错误扫描结果，请复核原件")
	}
	if err = alive(); err != nil {
		return err
	}
	current, err := safefile.Read(filepath.Join(p.Output, "device-info.txt"), 1<<20)
	if err != nil || !bytes.Equal(info, current) {
		return errors.New("核对设备所用的 Info 原件已更改")
	}
	job.LogSHA256 = check.SHA256
	job.Status = "captured"
	return nil
}

func waitHDWindow(parent context.Context, req Request, host hdHost) (*Operation, error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	for {
		if ctx.Err() != nil {
			return nil, errors.New("未获得新启动的 HD Tune 主窗口，确认授权、交互桌面及是否转交已有实例")
		}
		op, err := host.capture(ctx, req, "")
		if err == nil {
			return op, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("无法核对新启动的 HD Tune 主窗口: %w", err)
		case <-time.After(time.Second):
		}
	}
}

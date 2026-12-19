package appcore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
)

type SurfaceTarget struct {
	Source   string `json:"source"`
	Serial   string `json:"serial"`
	DeviceID string `json:"deviceId,omitempty"`
}

// Keep imported source names separate from the request submitted for scanning.
// Loading an old plan only previews records, never grants access to the disks.
type SurfaceBatchPlan struct {
	Request SurfaceRequest  `json:"request"`
	Sources []SurfaceTarget `json:"sources"`
}

type SurfaceEntry struct {
	Disposition       string          `json:"disposition,omitempty"`
	PreviousDirectory string          `json:"previousDirectory,omitempty"`
	Source            string          `json:"source"`
	Directory         string          `json:"directory"`
	Result            *surface.Result `json:"result,omitempty"`
	Error             string          `json:"error,omitempty"`
	Checkpoint        string          `json:"checkpoint,omitempty"`
}

// SurfaceRequest intentionally keeps the selected source independent of the
// checkpoint. An imported report must never cause a device to be opened.
type SurfaceRequest struct {
	AttachScreenshots bool            `json:"attachScreenshots,omitempty"`
	ResumeBatch       string          `json:"resumeBatch,omitempty"`
	LimitBytes        int64           `json:"limitBytes,omitempty"`
	Targets           []SurfaceTarget `json:"targets,omitempty"`
	Jobs              int             `json:"jobs,omitempty"`
	Policy            surface.Policy  `json:"policy"`
	RequireSmart      bool            `json:"requireSmart"`
	SmartIntervalSec  float64         `json:"smartIntervalSec"`
	Source            string          `json:"source"`
	Output            string          `json:"output"`
	Mode              string          `json:"mode"`
	Passes            int             `json:"passes"`
	Serial            string          `json:"serial"`
	DeviceID          string          `json:"deviceId,omitempty"`
	BlockKiB          int64           `json:"blockKiB"`
	TimeoutSec        float64         `json:"timeoutSec"`
	MaxErrors         int64           `json:"maxErrors"`
	ResumeFrom        string          `json:"resumeFrom"`
	PDF               bool            `json:"pdf"`
}

type SurfaceStatus struct {
	ScreenshotCount  int             `json:"screenshotCount,omitempty"`
	CaptureDirectory string          `json:"captureDirectory,omitempty"`
	LogCoverage      string          `json:"logCoverage,omitempty"`
	CaptureSHA256    string          `json:"captureSHA256,omitempty"`
	ReceiptSHA256    string          `json:"receiptSHA256,omitempty"`
	BatchDirectory   string          `json:"batchDirectory,omitempty"`
	IndexSHA256      string          `json:"indexSHA256,omitempty"`
	ImportTotal      int             `json:"importTotal,omitempty"`
	Imported         int             `json:"imported,omitempty"`
	Entries          []SurfaceEntry  `json:"entries,omitempty"`
	Paused           bool            `json:"paused"`
	ID               string          `json:"id"`
	State            string          `json:"state"`
	Directory        string          `json:"directory"`
	Request          SurfaceRequest  `json:"request"`
	Result           *surface.Result `json:"result,omitempty"`
	Error            string          `json:"error,omitempty"`
	Checkpoint       string          `json:"checkpoint,omitempty"`
	Report           string          `json:"report,omitempty"`
	PDF              string          `json:"pdf,omitempty"`
}

type surfaceTask struct {
	illustratedDigests map[string]string
	SurfaceStatus
	root   string
	cancel context.CancelFunc
	done   chan struct{}
}

func (t *surfaceTask) active() bool {
	return t != nil && (t.State == "running" || t.State == "stopping")
}

func (a *App) GetSurfaceTask() *SurfaceStatus {
	a.mu.Lock()
	t := a.surfaceTask
	if t == nil {
		a.mu.Unlock()
		return nil
	}
	s := t.SurfaceStatus
	s.Entries = slices.Clone(s.Entries)
	a.mu.Unlock()
	// Reflect controls received over CLI/MCP as well as requests from this window.
	if s.State == "running" && s.ImportTotal == 0 {
		if info, err := surfacebatch.Status(t.root); err == nil {
			s.Paused = info.Status == "paused"
		}
	}
	return &s
}

func (a *App) PauseSurfaceTask(id string, pause bool) error {
	a.mu.Lock()
	t := a.surfaceTask
	if !t.active() || t.ID != id || t.State != "running" || t.ImportTotal > 0 {
		a.mu.Unlock()
		return errors.New("没有运行中的读测任务")
	}
	a.mu.Unlock()
	op := "task-pause"
	if !pause {
		op = "task-resume"
	}
	_, err := surfacebatch.Control(op, t.root)
	return err
}

// Delayed stop requests from the previous run cannot cancel its successor.
func (a *App) StopSurfaceTask(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t := a.surfaceTask; t.active() && t.ID == id {
		t.State = "stopping"
		t.cancel()
	}
}

func (a *App) shutdownSurface() {
	a.mu.Lock()
	t := a.surfaceTask
	if t.active() {
		t.cancel()
	}
	a.mu.Unlock()
	if t != nil {
		<-t.done // wait for the last checkpoint and report
	}
}

func regularSurfaceFile(path string) error {
	if !filepath.IsAbs(path) || disk.IsDevicePath(path) {
		return errors.New("请使用普通文件的绝对路径")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("仅支持普通文件，不能使用目录、设备或符号链接")
	}
	return nil
}

// Both scan and import runners create their own subdirectory exclusively.
func surfaceOutput(parent, prefix string) (string, error) {
	if !filepath.IsAbs(parent) || disk.IsDevicePath(parent) {
		return "", errors.New("请选择报告保存目录")
	}
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		return "", errors.New("报告保存目录不可用")
	}
	return surfaceDestination(parent, prefix)
}

func surfaceDestination(parent, prefix string) (string, error) {
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	id := prefix + time.Now().Format("20060102-150405-") + hex.EncodeToString(suffix[:])
	return filepath.Join(parent, id), nil
}

// CheckSurfaceOutput performs the same physical-disk check as the runner
// without creating any files. Only explicitly selected devices may be probed.
func (a *App) CheckSurfaceOutput(paths []string, output string) error {
	if len(paths) < 1 || len(paths) > 64 || !filepath.IsAbs(output) || disk.IsDevicePath(output) {
		return errors.New("请选择设备和报告保存目录")
	}
	for _, path := range paths {
		if !disk.IsDevicePath(path) {
			return errors.New("请从设备列表选择检测源")
		}
		if err := disk.ValidateOutputPath(path, output); err != nil {
			return fmt.Errorf("报告保存位置不可用，请改选未参与检测的物理盘。%w", err)
		}
	}
	return nil
}

func (a *App) StartSurfaceTask(req SurfaceRequest) (*SurfaceStatus, error) {
	var shots []surface.ReportScreenshot
	if req.AttachScreenshots {
		if len(req.Targets) > 0 || req.ResumeBatch != "" {
			return nil, errors.New("批量检测请在完成后逐盘添加截图")
		}
		var err error
		shots, err = a.pickScreenshots()
		if err != nil || len(shots) == 0 {
			return nil, err
		}
	}
	return a.startSurfaceTask(req, shots)
}

func (a *App) startSurfaceTask(req SurfaceRequest, shots []surface.ReportScreenshot) (*SurfaceStatus, error) {
	opt, err := req.scanOptions()
	if err != nil {
		return nil, err
	}
	root, err := surfaceOutput(req.Output, "surface-")
	if err != nil {
		return nil, err
	}
	if req.ResumeFrom != "" {
		if err := regularSurfaceFile(req.ResumeFrom); err != nil {
			return nil, fmt.Errorf("断点不可用: %w", err)
		}
	}
	plan := surfacebatch.Request{Root: root, Prefix: "HDD", PDF: req.PDF, Opt: opt, Jobs: 1, ResumeBatch: req.ResumeBatch}
	var entries []SurfaceEntry
	dir := root
	if len(req.Targets) != 0 {
		if req.Source != "" || req.Serial != "" || req.DeviceID != "" || req.ResumeFrom != "" || (len(req.Targets) < 2 && req.ResumeBatch == "") || len(req.Targets) > 64 {
			return nil, errors.New("批次需明确选择 2–64 个来源，单盘断点不能用于整批续扫")
		}
		plan.Jobs = req.Jobs
		for i, target := range req.Targets {
			plan.Paths = append(plan.Paths, target.Source)
			plan.Serials = append(plan.Serials, strings.TrimSpace(target.Serial))
			if target.DeviceID != "" {
				if plan.DeviceIDs == nil {
					plan.DeviceIDs = make([]string, len(req.Targets))
				}
				plan.DeviceIDs[i] = target.DeviceID
			}
			entries = append(entries, SurfaceEntry{Source: target.Source, Directory: filepath.Join(root, fmt.Sprintf("%03d", i+1))})
		}
	} else {
		dir = filepath.Join(root, "001")
		plan.Paths = []string{req.Source}
	}
	for _, p := range plan.Paths {
		// An already completed disk may be unplugged. The batch runner reuses
		// those records and validates paths only when a read is actually needed.
		if req.ResumeBatch == "" && !disk.IsDevicePath(p) {
			if err := regularSurfaceFile(p); err != nil {
				return nil, fmt.Errorf("无法读取镜像: %w", err)
			}
		}
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	s := SurfaceStatus{Directory: dir, Request: req, Entries: entries}
	return a.launchSurface(root, s, func(ctx context.Context, t *surfaceTask) {
		a.runSurfaceTask(ctx, t, plan, shots)
	})
}

func (a *App) launchSurface(root string, s SurfaceStatus, run func(context.Context, *surfaceTask)) (*SurfaceStatus, error) {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.canChangeSource(); err != nil {
		return nil, err
	}
	a.parallelMu.Lock()
	defer a.parallelMu.Unlock()
	if a.parallelDone != nil {
		select {
		case <-a.parallelDone:
		default:
			return nil, errors.New("请先停止多盘文件扫描")
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.diskDumpCancel != nil {
		return nil, errors.New("请等镜像克隆结束后再启动任务")
	}
	s.ID, s.State = filepath.Base(root), "running"
	ctx, cancel := context.WithCancel(context.Background())
	t := &surfaceTask{SurfaceStatus: s, root: root, cancel: cancel, done: make(chan struct{})}
	s.Entries = slices.Clone(s.Entries)
	a.surfaceTask = t
	go run(ctx, t)
	return &s, nil
}

// The scanner reuses slices as it advances. Expose immutable snapshots so
// Wails can serialize an older poll while the next block is being measured.
func (a *App) publishSurface(t *surfaceTask, index int, r *surface.Result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var snapshot surface.Result
	if err := json.Unmarshal(b, &snapshot); err != nil {
		return err
	}
	a.mu.Lock()
	if len(t.Entries) == 0 {
		t.Result = &snapshot
	} else {
		t.Entries[index].Result = &snapshot
	}
	a.mu.Unlock()
	return nil
}

func surfaceFile(dir, name string) string {
	path := filepath.Join(dir, name)
	if regularSurfaceFile(path) != nil {
		return ""
	}
	return path
}

func (req SurfaceRequest) options() (surface.Options, error) {
	if req.Mode != "quick" && req.Mode != "full" && req.Mode != "deep" && req.Mode != "random" {
		return surface.Options{}, errors.New("无效的检测模式")
	}
	if req.LimitBytes != 0 {
		return surface.Options{}, errors.New("自定义读取范围仅限续扫时沿用")
	}
	if req.Passes < 1 || req.Passes > 5 || req.BlockKiB < 4 || req.BlockKiB > 16384 ||
		req.MaxErrors < 1 || req.MaxErrors > 10000 || req.TimeoutSec < 1 || req.TimeoutSec > 600 || req.SmartIntervalSec < 0 || req.SmartIntervalSec > 3600 {
		return surface.Options{}, errors.New("请检查轮数、块大小、超时和错误上限")
	}
	opt := surface.Options{
		Policy:        req.Policy,
		RequireSmart:  req.RequireSmart,
		SmartInterval: time.Duration(req.SmartIntervalSec * float64(time.Second)),
		Mode:          req.Mode,
		Passes:        req.Passes,
		Serial:        strings.TrimSpace(req.Serial),
		DeviceID:      req.DeviceID,
		BlockBytes:    req.BlockKiB * 1024,
		Timeout:       time.Duration(req.TimeoutSec * float64(time.Second)),
		MaxErrors:     req.MaxErrors,
		ResumeFrom:    req.ResumeFrom,
	}
	return opt, opt.Validate()
}

func resumableSurface(r *surface.Result, dir string) string {
	if r != nil && r.Status == "cancelled" && r.Fingerprint != "" && r.Attempted < r.Planned && !r.Risk() && r.Errors < r.Options.MaxErrors {
		return surfaceFile(dir, "progress.json")
	}
	return ""
}

func (a *App) runSurfaceTask(ctx context.Context, t *surfaceTask, plan surfacebatch.Request, shots []surface.ReportScreenshot) {
	defer close(t.done)
	defer t.cancel()
	plan.Progress = func(i int, current *surface.Result) error {
		return a.publishSurface(t, i, current)
	}
	b, err := surfacebatch.Run(ctx, plan)
	name := "report"
	if len(t.Entries) > 0 {
		name = "summary"
	}
	attached := 0
	var digests map[string]string
	if len(shots) > 0 && len(t.Entries) == 0 && ctx.Err() == nil && t.Result != nil && surfaceFile(t.Directory, "report.html") != "" {
		// The worker has joined. Check the target again before creating any extra files.
		e := disk.ValidateOutputPath(plan.Paths[0], t.Directory)
		if e == nil {
			e = writeIllustrated(ctx, t.Result, t.Directory, plan.PDF, shots)
		}
		if e != nil {
			err = errors.Join(err, fmt.Errorf("带图报告导出未完成: %w", e))
		}
		if surfaceFile(t.Directory, illustratedName+".html") != "" {
			name = illustratedName
			attached = len(shots)
			digests = make(map[string]string, 2)
			for _, ext := range []string{".html", ".pdf"} {
				if path := surfaceFile(t.Directory, illustratedName+ext); path != "" {
					digest, e := illustratedDigest(path)
					if e != nil {
						err = errors.Join(err, e)
						continue
					}
					digests[path] = digest
				}
			}
		}
	}
	html := surfaceFile(t.Directory, name+".html")
	pdf := surfaceFile(t.Directory, name+".pdf")
	// The worker group has joined. Build the final immutable view without
	// holding the app mutex across filesystem calls.
	entries := slices.Clone(t.Entries)
	byDir := map[string]surfacebatch.Item{}
	if b != nil {
		for _, item := range b.Items {
			byDir[item.Directory] = item
		}
	}
	for i, entry := range entries {
		item := byDir[entry.Directory]
		entries[i].Error = item.Error
		entries[i].Disposition = item.Disposition
		entries[i].PreviousDirectory = item.PreviousDirectory
		entries[i].Checkpoint = resumableSurface(entry.Result, entry.Directory)
	}
	checkpoint := resumableSurface(t.Result, t.Directory)
	a.mu.Lock()
	defer a.mu.Unlock()
	t.Entries, t.Report, t.PDF = entries, html, pdf
	t.ScreenshotCount = attached
	t.illustratedDigests = digests
	t.Checkpoint = checkpoint
	switch {
	case b != nil && b.Status == "cancelled", b == nil && errors.Is(err, context.Canceled):
		t.State = "cancelled"
		if b != nil && t.Checkpoint == "" {
			t.BatchDirectory = t.root
		}
		if t.Result != nil {
			t.Request.Serial = t.Result.Options.Serial
		}
	case err != nil || b == nil || b.Status != "complete":
		t.State = "failed"
	default:
		t.State = "completed"
	}
	if err != nil && (t.State == "failed" || !errors.Is(err, context.Canceled)) {
		t.Error = err.Error()
	}
}

// Review a saved report without reopening any path embedded in its contents.
func (a *App) LoadSurfaceReport(path string) (*surface.Result, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("请指定结果文件的绝对路径")
	}
	return surface.Load(path)
}

// LoadSurfaceCheckpoint restores a configuration, never a source or a
// destination. Both paths must be chosen explicitly by the operator.
func (a *App) LoadSurfaceCheckpoint(path string) (*SurfaceRequest, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("请指定断点的绝对路径")
	}
	r, err := surface.LoadCheckpoint(path)
	if err != nil {
		return nil, err
	}
	req := surfaceResumeConfig(r.Options)
	if r.IsDevice && r.Before != nil && req.Serial == "" {
		req.Serial = r.Before.Serial
	}
	req.ResumeFrom = path
	return &req, nil
}

func surfaceResumeConfig(o surface.Options) SurfaceRequest {
	mode := o.Mode
	if mode == "" {
		mode = "full"
	}
	return SurfaceRequest{
		Policy: o.Policy.Effective(), Mode: mode, Passes: max(1, o.Passes),
		Serial: o.Serial, DeviceID: o.DeviceID, BlockKiB: o.BlockBytes / 1024, TimeoutSec: o.Timeout.Seconds(), LimitBytes: o.LimitBytes,
		MaxErrors: o.MaxErrors, SmartIntervalSec: o.SmartInterval.Seconds(), RequireSmart: o.RequireSmart,
	}
}

// LoadSurfaceBatchPlan previews a cancelled or interrupted batch without
// following source paths. The caller must select a new output location and
// explicitly resubmit all source paths and device serials in their old order.
func (a *App) LoadSurfaceBatchPlan(dir string) (*SurfaceBatchPlan, error) {
	if !filepath.IsAbs(dir) || disk.IsDevicePath(dir) {
		return nil, errors.New("请选择原批次目录")
	}
	plan, err := surfacebatch.LoadPlan(dir)
	if err != nil {
		return nil, err
	}
	if len(plan.Paths) < 1 || len(plan.Paths) > 64 {
		return nil, errors.New("桌面批次续扫支持 1–64 个来源，超出上限请使用 CLI")
	}
	if len(plan.Serials) > 0 && len(plan.Serials) != len(plan.Paths) {
		return nil, errors.New("批次序列号与来源数量不一致")
	}
	req := surfaceResumeConfig(plan.Opt)
	req.ResumeBatch, req.Jobs, req.PDF = dir, plan.Jobs, plan.PDF
	req.Serial, req.DeviceID = "", ""
	preview := SurfaceBatchPlan{Request: req}
	for i, path := range plan.Paths {
		var serial string
		if len(plan.Serials) > 0 {
			serial = plan.Serials[i]
		}
		deviceID := plan.DeviceIDAt(i)
		if disk.IsDevicePath(path) != (serial != "" || deviceID != "") {
			return nil, errors.New("批次缺少可核对的设备标识")
		}
		preview.Sources = append(preview.Sources, SurfaceTarget{Source: path, Serial: serial, DeviceID: deviceID})
	}
	return &preview, nil
}

// Reload the exact saved options. In particular, custom CLI byte ranges and
// nanosecond durations must not be rounded through the JS number format.
func (req SurfaceRequest) scanOptions() (surface.Options, error) {
	if req.ResumeBatch != "" {
		if req.ResumeFrom != "" || req.Source != "" || req.Serial != "" || req.DeviceID != "" || len(req.Targets) < 1 || len(req.Targets) > 64 || !filepath.IsAbs(req.ResumeBatch) || disk.IsDevicePath(req.ResumeBatch) {
			return surface.Options{}, errors.New("请逐项确认原批次的全部来源")
		}
		prior, err := surfacebatch.LoadPlan(req.ResumeBatch)
		if err != nil {
			return surface.Options{}, err
		}
		if len(prior.Paths) != len(req.Targets) {
			return surface.Options{}, errors.New("续扫来源数量与原批次不符")
		}
		for i, t := range req.Targets {
			var serial string
			if len(prior.Serials) > i {
				serial = prior.Serials[i]
			}
			if t.Source != prior.Paths[i] || t.Serial != serial || t.DeviceID != prior.DeviceIDAt(i) {
				return surface.Options{}, fmt.Errorf("第 %d 项的来源或设备标识与原批次不符", i+1)
			}
		}
		return prior.Opt, nil
	}
	if req.ResumeFrom == "" {
		return req.options()
	}
	if !filepath.IsAbs(req.ResumeFrom) || req.Source == "" || len(req.Targets) != 0 {
		return surface.Options{}, errors.New("请重新选择单盘断点和原来源")
	}
	prev, err := surface.LoadCheckpoint(req.ResumeFrom)
	if err != nil {
		return surface.Options{}, err
	}
	if req.DeviceID != "" && req.DeviceID != prev.Options.DeviceID {
		return surface.Options{}, errors.New("与断点的设备标识不符")
	}
	if prev.IsDevice && prev.Before != nil && req.Serial != "" && req.Serial != prev.Before.Serial {
		return surface.Options{}, errors.New("与断点的设备序列号不符")
	}
	opt := prev.Options
	opt.ResumeFrom = req.ResumeFrom
	return opt, nil
}

// ExportSurfaceReport consumes only a previously measured result.json. It
// never follows source paths from that report or overwrites the original.
func (a *App) ExportSurfaceReport(path, output string, pdf bool) (string, error) {
	r, err := a.LoadSurfaceReport(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(output) {
		return "", errors.New("请选择报告保存目录")
	}
	shots, err := archivedScreenshots(path, r)
	if err != nil {
		return "", fmt.Errorf("无法核验原带图报告，可重新选择截图导出: %w", err)
	}
	dir, err := os.MkdirTemp(output, "surface-report-*")
	if err != nil {
		return "", err
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	err = surface.Export(ctx, dir, r, pdf && len(shots) == 0)
	if err == nil && len(shots) > 0 {
		err = writeIllustrated(ctx, r, dir, pdf, shots)
	}
	if err != nil {
		return "", fmt.Errorf("导出未完成，已生成的文件保留在 %s: %w", dir, err)
	}
	return dir, nil
}

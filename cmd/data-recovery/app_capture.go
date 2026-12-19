package appcore

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"data-recovery/internal/windowcapture"
)

type capturePlan struct {
	request  windowcapture.Request
	approval string
	expires  time.Time
}

type CapturePreview struct {
	Approval string         `json:"approval"`
	Plan     map[string]any `json:"plan"`
}

func (a *App) ListSurfaceCaptureWindows() ([]windowcapture.Window, error) {
	return windowcapture.ListWindows(a.ctx)
}

// The WebView may only request a preview. It cannot pass an executable,
// child arguments, a previously approved command or an existing output.
func (a *App) PreviewSurfaceCapture(tool string, pid, count, interval int, output, log string, waitLogSeconds int, finalFrame, pdf bool) (*CapturePreview, error) {
	a.mu.Lock()
	a.capturePlan = nil
	a.mu.Unlock()
	// Generate names only. The Windows helper validates drive type and each
	// parent before probing the leaf, including mapped drives and junctions.
	if !filepath.IsAbs(output) || filepath.Clean(output) != output {
		return nil, errors.New("请使用规范的本地绝对路径")
	}
	root, err := surfaceDestination(output, "surface-capture-")
	if err != nil {
		return nil, err
	}
	req := windowcapture.Request{Tool: tool, ProcessID: pid, Count: count, Interval: interval, Output: root, ImportOutput: root + "-report", Log: log, WaitLog: waitLogSeconds, FinalFrame: finalFrame, PDF: pdf}
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	defer cancel()
	op, err := windowcapture.Run(ctx, req, "")
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.capturePlan = &capturePlan{request: req, approval: op.Approval, expires: time.Now().Add(10 * time.Minute)}
	a.mu.Unlock()
	return &CapturePreview{op.Approval, op.Plan}, nil
}

// A single-use digest is bound to the exact preview, including the log hash
// and window identity. PowerShell computes it again before writing any files.
func (a *App) StartSurfaceCapture(approval string) (*SurfaceStatus, error) {
	a.mu.Lock()
	p := a.capturePlan
	a.capturePlan = nil
	a.mu.Unlock()
	if p == nil || approval == "" || p.approval != approval || !time.Now().Before(p.expires) {
		return nil, errors.New("请重新预览窗口并确认本次采集")
	}
	req := p.request
	total := req.Count
	if req.Log != "" {
		total++
	}
	root := req.ImportOutput
	s := SurfaceStatus{Directory: root, CaptureDirectory: req.Output, ImportTotal: total, Request: SurfaceRequest{Output: filepath.Dir(root), PDF: req.PDF}}
	return a.launchSurface(root, s, func(ctx context.Context, t *surfaceTask) {
		defer close(t.done)
		defer t.cancel()
		op, err := windowcapture.Run(ctx, req, approval)
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				t.State = "cancelled"
			} else {
				t.State = "failed"
				t.Error = err.Error()
			}
			return
		}
		t.IndexSHA256 = op.Result.Import.Index
		t.CaptureSHA256 = op.Result.CaptureHash
		t.ReceiptSHA256 = op.Result.Import.Receipt
		t.LogCoverage = op.Result.LogCoverage
		t.Imported = total
		t.Report = surfaceFile(root, "summary.html")
		if req.PDF {
			t.PDF = surfaceFile(root, "summary.pdf")
		}
		t.State = "completed"
	})
}

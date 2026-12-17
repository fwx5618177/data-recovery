package appcore

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"data-recovery/internal/disk"
	"data-recovery/internal/surfaceimport"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Only the native file picker supplies input paths. Cancel keeps the current
// scan or report intact and does not create a directory.
func (a *App) StartSurfaceImport(output string, pdf bool) (*SurfaceStatus, error) {
	files, err := wailsRuntime.OpenMultipleFilesDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: "HD Tune / Victoria",
		Filters: []wailsRuntime.FileFilter{
			{DisplayName: "HD Tune / Victoria", Pattern: "*.txt;*.log;*.csv;*.json;*.png;*.jpg;*.jpeg"},
		},
	})
	if err != nil || len(files) == 0 {
		return nil, err
	}
	return a.startSurfaceImport(files, output, pdf)
}

func (a *App) startSurfaceImport(files []string, output string, pdf bool) (*SurfaceStatus, error) {
	if len(files) == 0 || len(files) > 256 {
		return nil, errors.New("请一次选择 1–256 份检测记录")
	}
	for _, path := range files {
		if !filepath.IsAbs(path) || disk.IsDevicePath(path) {
			return nil, errors.New("只能导入普通文件")
		}
	}
	root, err := surfaceOutput(output, "surface-import-")
	if err != nil {
		return nil, err
	}
	s := SurfaceStatus{
		Directory: root, ImportTotal: len(files),
		Request: SurfaceRequest{Output: output, PDF: pdf},
	}
	opt := surfaceimport.Options{Output: root, Files: slices.Clone(files), PDF: pdf}
	return a.launchSurface(root, s, func(ctx context.Context, t *surfaceTask) {
		defer close(t.done)
		defer t.cancel()
		batch, err := surfaceimport.Run(ctx, opt)
		var imported int
		var html, pdfPath string
		if batch != nil {
			for _, item := range batch.Items {
				if item.Data != nil && item.Error == "" {
					imported++
				}
			}
			html = surfaceFile(root, "summary.html")
			pdfPath = surfaceFile(root, "summary.pdf")
		}

		a.mu.Lock()
		defer a.mu.Unlock()
		if batch != nil {
			t.IndexSHA256 = batch.IndexSHA256
		}
		t.Imported, t.Report, t.PDF = imported, html, pdfPath
		switch {
		case errors.Is(err, context.Canceled) || ctx.Err() != nil && (imported < t.ImportTotal || pdf && pdfPath == ""):
			t.State = "cancelled"
		case err != nil:
			t.State, t.Error = "failed", err.Error()
		default:
			t.State = "completed"
		}
	})
}

// Use the path published by the current task, never one supplied by the UI
// or found in an imported document.
func (a *App) OpenSurfaceReport(id string, pdf bool) error {
	a.mu.Lock()
	t := a.surfaceTask
	if t == nil || t.ID != id || t.active() {
		a.mu.Unlock()
		return errors.New("请先选择已完成的任务")
	}
	verify := t.ImportTotal > 0 && t.IndexSHA256 != ""
	path := t.Report
	if pdf {
		path = t.PDF
	}
	illustrated := t.ScreenshotCount > 0
	expected := t.illustratedDigests[path]
	a.mu.Unlock()
	if illustrated {
		actual, err := illustratedDigest(path)
		if err != nil || expected == "" || actual != expected {
			return errors.New("带图报告与生成时不一致，无法打开")
		}
	}
	if verify {
		check, err := a.VerifySurfaceImport(id)
		if err != nil {
			return err
		}
		if check == nil || !check.Intact || !check.Pinned {
			return errors.New("归档核验未通过，无法打开报告")
		}
	}
	if err := regularSurfaceFile(path); err != nil {
		return err
	}
	return a.OpenFolder(path)
}

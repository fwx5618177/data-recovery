package appcore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/surface"
	"data-recovery/internal/surfaceimport"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const illustratedName = "report-with-screenshots"
const maxIllustratedBytes = 512 << 20

func archivedScreenshots(result string, r *surface.Result) ([]surface.ReportScreenshot, error) {
	if !strings.EqualFold(filepath.Base(result), "result.json") {
		return nil, nil
	}
	path := filepath.Join(filepath.Dir(result), illustratedName+".html")
	if err := regularSurfaceFile(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := &io.LimitedReader{R: f, N: maxIllustratedBytes + 1}
	shots, err := surfaceimport.ReadReportScreenshots(reader, r)
	if reader.N == 0 {
		return nil, errors.New("带图报告超过 512 MiB")
	}
	return shots, err
}

func illustratedDigest(path string) (string, error) {
	if err := regularSurfaceFile(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxIllustratedBytes+1))
	if err != nil {
		return "", err
	}
	if n == 0 || n > maxIllustratedBytes {
		return "", errors.New("带图报告为空或超过 512 MiB")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (a *App) pickScreenshots() ([]surface.ReportScreenshot, error) {
	paths, err := wailsRuntime.OpenMultipleFilesDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title:   "选择同一块盘的 HD Tune / Victoria 截图（最多 8 张）",
		Filters: []wailsRuntime.FileFilter{{DisplayName: "PNG / JPEG", Pattern: "*.png;*.jpg;*.jpeg"}},
	})
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	return surfaceimport.PrepareScreenshots(paths)
}

// Keep report.html byte-for-byte reproducible by surface-audit. A user
// supplied image is supplementary and must never affect the native grade.
func writeIllustrated(ctx context.Context, r *surface.Result, dir string, pdf bool, shots []surface.ReportScreenshot) error {
	if len(shots) == 0 {
		return errors.New("未选择截图")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	html := filepath.Join(dir, illustratedName+".html")
	if err := surface.WriteAtomic(html, func(w io.Writer) error { return r.HTMLWithScreenshots(w, shots) }); err != nil {
		return err
	}
	if pdf {
		return surface.PrintPDF(ctx, html, filepath.Join(dir, illustratedName+".pdf"))
	}
	return nil
}

// ExportSurfaceScreenshots works offline, even if the disk has been removed.
// Never open a device path embedded in a historical result.
func (a *App) ExportSurfaceScreenshots(path, output string, pdf bool) (string, error) {
	shots, err := a.pickScreenshots()
	if err != nil || len(shots) == 0 {
		return "", err
	}
	return exportIllustrated(a.ctx, path, output, pdf, shots)
}

func exportIllustrated(ctx context.Context, path, output string, pdf bool, shots []surface.ReportScreenshot) (string, error) {
	if !filepath.IsAbs(path) || !filepath.IsAbs(output) {
		return "", errors.New("请选择结果文件和报告目录")
	}
	r, err := surface.Load(path)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(output, "surface-report-*")
	if err != nil {
		return "", err
	}
	if err = surface.SaveJSON(filepath.Join(dir, "result.json"), r); err == nil {
		err = writeIllustrated(ctx, r, dir, pdf, shots)
	}
	if err != nil {
		return "", fmt.Errorf("带图报告导出未完成，已生成的文件保留在 %s: %w", dir, err)
	}
	return dir, nil
}

// ExportIllustrated is the explicit-path counterpart of the desktop picker.
func (l LocalTools) ExportIllustrated(path, output string, pdf bool, files []string) (string, error) {
	shots, err := surfaceimport.PrepareScreenshots(files)
	if err != nil {
		return "", err
	}
	return exportIllustrated(l.ctx, path, output, pdf, shots)
}

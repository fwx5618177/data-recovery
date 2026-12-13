package appcore

import (
	"context"
	"fmt"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"data-recovery/internal/backup"
	"data-recovery/internal/desktoptools"
	"data-recovery/internal/ocr"
)

// updateRepoOwner / updateRepoName 指向本项目的 GitHub 仓库，用于版本检查。
//
// 发版时通过 -ldflags 在 CI 里注入真实值，避免源码里把 fork 写死：
//
//	go build -ldflags "-X data-recovery/cmd/data-recovery.updateRepoOwner=MyOrg -X data-recovery/cmd/data-recovery.updateRepoName=data-recovery"
//
// 开发构建不配置仓库，默认跳过后台检查。
var (
	updateRepoOwner = ""
	updateRepoName  = ""
)

// InstallTesseractViaWinget 请求用户确认安装 Tesseract OCR。
func (a *App) InstallTesseractViaWinget() error {
	return a.confirmToolInstall("tesseract")
}

func (a *App) confirmToolInstall(name string) error {
	if a.headless || a.ctx == nil {
		return fmt.Errorf("需要在桌面窗口确认安装")
	}
	plan, err := desktoptools.Plan(name)
	if err != nil {
		return err
	}
	answer, err := wailsRuntime.MessageDialog(a.ctx, wailsRuntime.MessageDialogOptions{
		Type: wailsRuntime.QuestionDialog, DefaultButton: "No", Title: "确认联网安装",
		Message: fmt.Sprintf("是否联网安装 %s？\n\n软件源 %s\n程序 %s\n\n确认将接受软件源和软件包的许可协议，并安装当前可用版本。不会主动升级已安装版本。Windows 可能请求管理员授权。", plan.PackageID, plan.SourceURL, plan.Executable),
	})
	if err != nil {
		return err
	}
	if answer != "Yes" {
		return fmt.Errorf("已取消安装")
	}
	return desktoptools.InstallChecked(a.ctx, name, plan.Digest)
}

// ============================================================
// "接通 orphaned 包"IPC 批次 —— backup / dedup / forensics / gpt /
// netfs / ocr / parallel / sed 的对外方法
// ============================================================

// ScheduleBackup 把恢复目录加到系统定时备份（cron / schtasks）。
// 用户场景：数据找回后想把它定期同步到另一块盘。
func (a *App) ScheduleBackup(sourceDir, destDir string, hourOfDay int) error {
	s := backup.Schedule{
		SourceDir: sourceDir,
		DestDir:   destDir,
		HourOfDay: hourOfDay,
		Frequency: "daily",
	}
	return s.Install()
}

// UnscheduleBackup 取消定时备份
func (a *App) UnscheduleBackup() error {
	return backup.Schedule{}.Uninstall()
}

// BackupInstallCommand 仅给用户看"将要执行的命令"，方便审核
func (a *App) BackupInstallCommand(sourceDir, destDir string, hourOfDay int) (string, error) {
	return backup.Schedule{
		SourceDir: sourceDir, DestDir: destDir, HourOfDay: hourOfDay, Frequency: "daily",
	}.GenerateInstallCommand()
}

// OCRImage 对一张图做 OCR
func (a *App) OCRImage(imagePath string, langs []string) (string, error) {
	return ocr.Recognize(imagePath, langs)
}

// OCRSearch 在一批指定图片里找含 keyword 文字的（保留兼容老调用）
func (a *App) OCRSearch(imagePaths []string, keyword string, langs []string) []string {
	return ocr.SearchInImages(imagePaths, keyword, langs)
}

// OCRStatus 给前端 OCR Modal 用 —— 拿"OCR 当前能不能用 + 装了哪些语言"摘要
func (a *App) OCRStatus() *ocr.Status {
	return ocr.QueryStatus()
}

// OCRListLanguages 列所有可用语言（已装 + 可下载），供 Modal 渲染
func (a *App) OCRListLanguages() ([]ocr.LanguageInfo, error) {
	return ocr.ListAvailableLanguages()
}

// OCRDownloadLanguage 从 tessdata_fast 官方仓库下载某语言到 cache
func (a *App) OCRDownloadLanguage(code string) error {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	return ocr.DownloadLanguage(ctx, code)
}

// OCRDeleteLanguage 删除已下载的语言（内置 eng/chi_sim 不允许删）
func (a *App) OCRDeleteLanguage(code string) error {
	return ocr.DeleteLanguage(code)
}

// OCRSearchDirectory 走一个目录里的所有图片，OCR + 关键词搜，事件流式推送进度。
//
// 前端事件流：
//   - "ocr:progress" { current, total, currentFile, hitCount }
//   - "ocr:hit"      { path }
//   - "ocr:done"     { hits []string }   或   "ocr:error" { message }
//
// 函数本身立即返回（goroutine 跑实际工作），前端通过事件接结果。
// 同时只允许一个搜索在跑：再调一次会让旧的 ctx cancel。
func (a *App) OCRSearchDirectory(dir, keyword string, langs []string) error {
	a.ocrMu.Lock()
	if a.updateInstalling() {
		a.ocrMu.Unlock()
		return errUpdateBusy
	}
	if a.ocrCancel != nil {
		a.ocrCancel()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.ocrCancel = cancel
	a.ocrMu.Unlock()

	go func() {
		defer func() {
			a.ocrMu.Lock()
			if a.ocrCancel != nil {
				cancel := a.ocrCancel
				a.ocrCancel = nil
				_ = cancel
			}
			a.ocrMu.Unlock()
		}()
		hits, err := ocr.SearchInDirectory(
			ctx, dir, keyword, langs,
			func(p ocr.SearchProgress) {
				wailsRuntime.EventsEmit(a.ctx, "ocr:progress", p)
			},
			func(path string) {
				wailsRuntime.EventsEmit(a.ctx, "ocr:hit", map[string]any{"path": path})
			},
		)
		if err != nil {
			wailsRuntime.EventsEmit(a.ctx, "ocr:error", map[string]any{"message": err.Error()})
			return
		}
		wailsRuntime.EventsEmit(a.ctx, "ocr:done", map[string]any{"hits": hits, "count": len(hits)})
	}()
	return nil
}

// OCRCancelSearch 让正在跑的 OCRSearchDirectory 立刻退出（用户点 Modal 关闭 / 取消）
func (a *App) OCRCancelSearch() {
	a.ocrMu.Lock()
	defer a.ocrMu.Unlock()
	if a.ocrCancel != nil {
		a.ocrCancel()
		a.ocrCancel = nil
	}
}

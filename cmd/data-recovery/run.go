// Package appcore 是 DataRecoveryMaster 的核心 App 实现。
//
// 之前所有 App 方法和 Wails 配置都堆在 root 的 package main。v2.8.47 重构：
//   - App 结构 + 100+ IPC 方法 + admin 提权 / wails 装配全部搬到 appcore
//   - root main.go 退化成几十行的 thin bootloader（embed assets + 调 appcore.Run）
//   - 测试紧邻代码而不再被困在 package main
//
// 调用方（main.go）只需要：
//
//	//go:embed all:frontend/dist
//	var assets embed.FS
//	func main() { os.Exit(appcore.Run(assets)) }
package appcore

import (
	"context"
	"embed"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"data-recovery/internal/logging"
	"data-recovery/internal/updater"
)

// Run 启动整个应用 —— 含 updater apply mode 检测 / 管理员提权 / 静默更新 /
// Wails 主循环。返回 process exit code（0 = 成功）。
//
// assets 来自 root main.go 的 //go:embed all:frontend/dist —— 因为 embed
// 路径相对于源文件，必须在 root 声明。其它一切搬到本包。
func Run(assets embed.FS) int {
	// 优先把日志切到"用户配置目录/logs/"下，方便诊断包导出时一并带上
	if cfgDir, err := os.UserConfigDir(); err == nil && !isUnixRoot() {
		_ = logging.EnableFileLogging(filepath.Join(cfgDir, "data-recovery", "logs"))
	}
	defer logging.Close()

	bootLogger := logging.L().With("component", "boot")

	app := NewApp()
	if handled, err := updater.RunDesktopHelper(app.updatePause != ""); handled {
		if err != nil {
			bootLogger.Error("更新进程失败", "err", err)
			return 1
		}
		return 0
	}
	if !updater.InHealthCheck() {
		if app.applyPendingUpdateOnStartup() {
			return 0
		}
		// 使用普通用户权限更新，磁盘操作仍可由用户显式提权。
		if os.Getenv("DATA_RECOVERY_AUTO_ELEVATE") == "1" {
			relaunched, err := ensureAdminPrivileges()
			if err != nil {
				bootLogger.Error("无法获取管理员权限", "err", err)
				return 1
			}
			if relaunched {
				return 0
			}
		}
	}
	err := wails.Run(&options.App{
		Title:     "数据恢复大师",
		Width:     1280,
		Height:    800,
		MinWidth:  960,
		MinHeight: 640,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 244, G: 239, B: 231, A: 1},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		// v2.8.16: 关闭按钮二次确认 —— 防止扫描跑到一半被误关
		OnBeforeClose: app.onBeforeClose,
		Bind: []interface{}{
			app,
		},
		Mac: &mac.Options{TitleBar: mac.TitleBarHiddenInset()},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
		},
		// 启用 OS 级文件拖拽：用户把磁盘镜像 / .img / .raw 拖到窗口任意位置即可触发扫描。
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop:     true,
			DisableWebViewDrop: false,
		},
		OnDomReady: func(ctx context.Context) {
			app.bindFileDrop(ctx)
		},
	})
	if err != nil {
		bootLogger.Error("Wails 启动失败", "err", err)
		return 1
	}
	return 0
}

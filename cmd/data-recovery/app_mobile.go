package appcore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"data-recovery/internal/backup"
	"data-recovery/internal/mtp"
	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

// ====================================================================
// iOS 本地备份（Batch 3）
// ====================================================================

// DiscoverIOSBackups 列出本机 MobileSync/Backup 下的所有 iOS 备份。
// UI 展示让用户挑一个；加密的会在前端看到锁标和"需要密码"提示。
func (a *App) DiscoverIOSBackups() ([]recovery.IOSBackupInfo, error) {
	return a.engine.DiscoverIOSBackups()
}

// StartIOSBackupScan 后台扫描指定备份目录。
//
//	password == "":  对未加密备份直接扫；对加密备份立即发 scan:error "encrypted"，前端弹密码框。
//	password 非空:   对加密备份做 keybag unlock + Manifest.db 解密 + 文件 enumerate。
//
// 与盘扫描复用同一套 scan:progress / scan:fileFound / scan:completed 事件。
func (a *App) StartIOSBackupScan(backupPath, password string) error {
	return a.startFileScan(backupPath, "ios", &a.iosScanCancel, func(ctx context.Context, cb recovery.ScanCallbacks) error {
		_, err := a.engine.ScanIOSBackup(ctx, backupPath, password, cb.OnProgress, cb.OnFileFound)
		return err
	})
}

// StopIOSBackupScan 取消正在进行的 iOS 备份扫描。
func (a *App) StopIOSBackupScan() {
	a.mu.Lock()
	c := a.iosScanCancel
	a.iosScanCancel = nil
	a.mu.Unlock()
	if c != nil {
		c()
	}
}

// ====================================================================
// Android `.ab` 备份（Batch 4）
// ====================================================================

// SelectAndroidBackup 让用户选一个 .ab 文件。
func (a *App) SelectAndroidBackup() (string, error) {
	dir, err := wailsRuntime.OpenFileDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: "选择 Android 备份 (.ab) 文件",
		Filters: []wailsRuntime.FileFilter{
			{DisplayName: "Android Backup", Pattern: "*.ab"},
		},
	})
	if err != nil {
		return "", err
	}
	return dir, nil
}

// InspectAndroidBackup 仅读 .ab 头部判断是否加密，UI 据此决定是否弹密码框。
func (a *App) InspectAndroidBackup(path string) (*recovery.AndroidBackupInfo, error) {
	return a.engine.InspectAndroidBackup(path)
}

// StartAndroidBackupScan 后台扫描 .ab 备份。事件流和盘扫描共用。
//
//	password == ""        非加密：正常扫；加密：发 android:passwordRequired
//	password 非空         加密：解锁后扫
func (a *App) StartAndroidBackupScan(backupPath, password string) error {
	return a.startFileScan(backupPath, "android", &a.androidScanCancel, func(ctx context.Context, cb recovery.ScanCallbacks) error {
		_, err := a.engine.ScanAndroidBackup(ctx, backupPath, password, cb.OnProgress, cb.OnFileFound)
		return err
	})
}

// StopAndroidBackupScan 取消正在进行的 Android 备份扫描。
func (a *App) StopAndroidBackupScan() {
	a.mu.Lock()
	c := a.androidScanCancel
	a.androidScanCancel = nil
	a.mu.Unlock()
	if c != nil {
		c()
	}
}

// ====================================================================
// 云端备份本地发现（iCloud/OneDrive/Google Drive/Dropbox 同步文件夹扫描）
// ====================================================================

// CloudBackupFinding 给前端的发现结果（Provider 字符串化让 JSON 友好）
type CloudBackupFinding struct {
	Provider    string `json:"provider"`    // "iCloud" / "OneDrive" / ...
	Kind        string `json:"kind"`        // "iOS-MobileSync" / "Android-AB"
	Path        string `json:"path"`        // 备份绝对路径
	SizeBytes   int64  `json:"sizeBytes"`   //
	CloudRoot   string `json:"cloudRoot"`   // 它所在的同步根（"它在你 OneDrive 里"）
	Description string `json:"description"` //
}

// CloudSyncRootInfo 给前端的同步根列表项
type CloudSyncRootInfo struct {
	Provider string `json:"provider"`
	Path     string `json:"path"`
	Reason   string `json:"reason"`
}

// DiscoverCloudSyncRoots 列出本机所有云同步根（仅返回真实存在的目录）
func (a *App) DiscoverCloudSyncRoots() []CloudSyncRootInfo {
	roots := backup.DiscoverCloudSyncRoots()
	out := make([]CloudSyncRootInfo, 0, len(roots))
	for _, r := range roots {
		out = append(out, CloudSyncRootInfo{
			Provider: string(r.Provider), Path: r.Path, Reason: r.Reason,
		})
	}
	return out
}

// ScanCloudForBackups 扫所有云同步根找其中的 iOS/Android 备份文件
//
// 这是"零网络"哲学：不调任何云 API，只扫已经被同步客户端拉到本地的副本。
func (a *App) ScanCloudForBackups() []CloudBackupFinding {
	roots := backup.DiscoverCloudSyncRoots()
	hits := backup.FindBackupsInCloudRoots(roots, 5)
	out := make([]CloudBackupFinding, 0, len(hits))
	for _, h := range hits {
		out = append(out, CloudBackupFinding{
			Provider: string(h.Provider), Kind: h.BackupKind,
			Path: h.Path, SizeBytes: h.SizeBytes,
			CloudRoot: h.CloudRoot, Description: h.Description,
		})
	}
	return out
}

// ====================================================================
// MTP / 手机直连（Batch 8）
// ====================================================================

// MTPDeviceInfo 是给前端的简化 Android device 描述
type MTPDeviceInfo struct {
	Serial  string `json:"serial"`
	State   string `json:"state"`
	Model   string `json:"model"`
	Product string `json:"product"`
}

// MTPStatus 给前端用来判断是否能用 MTP 功能
type MTPStatus struct {
	Available  bool   `json:"available"`
	Version    string `json:"version,omitempty"`
	InstallURL string `json:"installURL,omitempty"`
}

// MTPCheck 返回当前环境的 MTP 直连可用性。前端 WelcomePage 启动时调一次，
// 决定是否显示"手机直连"入口。
func (a *App) MTPCheck() MTPStatus {
	if !mtp.AdbAvailable() {
		return MTPStatus{
			Available:  false,
			InstallURL: "https://developer.android.com/tools/releases/platform-tools",
		}
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	return MTPStatus{
		Available: true,
		Version:   mtp.AdbVersion(ctx),
	}
}

// InstallADBViaWinget 请求用户确认安装包含 adb 的 Google Platform Tools。
func (a *App) InstallADBViaWinget() error {
	return a.confirmToolInstall("adb")
}

// MTPListDevices 列出当前插着的 Android 设备（adb 可见的）。
// 没装 adb 时返回友好错误，前端据此引导用户。
func (a *App) MTPListDevices() ([]MTPDeviceInfo, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	devs, err := mtp.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MTPDeviceInfo, 0, len(devs))
	for _, d := range devs {
		out = append(out, MTPDeviceInfo{
			Serial:  d.Serial,
			State:   d.State,
			Model:   d.Model,
			Product: d.Product,
		})
	}
	return out, nil
}

// MTPPullDirectoryAndScan 把手机端 srcPath（如 "/sdcard/DCIM"）整个目录拉到本地
// destDir，然后跑一次"扫描本地目录"——上层文件系统扫描器对普通目录原生支持，
// 不需要懂 MTP。
//
// 设计选择：先 pull 后 scan 而不是流式扫描，因为：
//  1. adb pull 有官方进度，用户能看到拉了多少
//  2. 拉完一份本地副本后扫描是只读的；万一手机断开也不丢已拉部分
//  3. 拉到本地后用户可以反复扫不同 mode（fast / full / deep）
func (a *App) MTPPullDirectoryAndScan(serial, srcPath, destDir, mode string) error {
	if serial == "" || srcPath == "" || destDir == "" {
		return fmt.Errorf("serial / srcPath / destDir 不能为空")
	}
	if mode == "" {
		mode = string(types.ScanFull)
	}

	a.mu.Lock()
	if a.engine.IsScanning() {
		a.mu.Unlock()
		return fmt.Errorf("已有扫描任务正在执行，请先停止当前扫描")
	}
	a.mu.Unlock()

	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	if a.installing || a.mtpPullCancel != nil {
		a.mu.Unlock()
		cancel()
		return errUpdateBusy
	}
	a.mtpPullCancel = cancel
	a.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			a.mu.Lock()
			a.mtpPullCancel = nil
			a.mu.Unlock()
		}()
		wailsRuntime.EventsEmit(a.ctx, "mtp:pullStarted", map[string]string{
			"serial": serial, "src": srcPath, "dest": destDir,
		})
		appLogger.Info("MTP pull 开始", "serial", serial, "src", srcPath, "dest", destDir)

		if err := mtp.PullDirectory(ctx, serial, srcPath, destDir); err != nil {
			appLogger.Warn("MTP pull 失败", "err", err)
			wailsRuntime.EventsEmit(a.ctx, "mtp:pullError", err.Error())
			return
		}
		wailsRuntime.EventsEmit(a.ctx, "mtp:pullCompleted", destDir)
		appLogger.Info("MTP pull 完成，枚举本地副本作为扫描结果", "path", destDir)

		// v2.8.53 修复：之前 StartScan(destDir, mode) 把目录当 disk image 传给
		// disk reader → "镜像路径是目录，不是文件" 错误 → 用户报"扫描结果为 0"。
		// ADB pull 已经是文件级别拷贝（手机文件系统内容直接落到本地），不需要再
		// 跑 carver 雕刻。直接遍历目录把每个文件 emit 成 RecoveredFile 即可，
		// 用户可以挑选后用普通 recovery 流程 cp 到输出目录。
		if err := a.enumerateLocalAsRecovered(destDir, "adb-pull", mode); err != nil {
			a.emitEvent("scan:error", err.Error())
		}
	}()
	return nil
}

// enumerateLocalAsRecovered 把本地目录的文件列举成 RecoveredFile 流，
// 走标准 scan:fileFound / scan:completed 事件。适用 ADB pull / 文件夹拖入
// 等"已经在本地"的来源 —— 跳过 carver 雕刻，让用户直接挑文件恢复（cp 到输出目录）。
//
// 调用方负责确保目录存在。
func (a *App) enumerateLocalAsRecovered(dir, source, mode string) error {
	return a.startFileScan(dir, mode, nil, func(ctx context.Context, cb recovery.ScanCallbacks) error {
		return a.engine.ScanLocalDirectory(ctx, dir, source, cb.OnFileFound)
	})
}

// CancelMTPPull 取消进行中的 ADB pull 任务。
// 如果当前没有 pull 在跑，返回 nil（幂等）。
func (a *App) CancelMTPPull() error {
	a.mu.Lock()
	c := a.mtpPullCancel
	a.mu.Unlock()
	if c == nil {
		return nil
	}
	c()
	appLogger.Info("用户取消 MTP pull")
	return nil
}

// ====================================================================
// 手机块级直读 + PTP + iOS 直连
// ====================================================================

// AndroidPartitionInfo 给前端的分区描述
type AndroidPartitionInfo struct {
	Name      string `json:"name"`      // userdata / system / boot ...
	BlockNode string `json:"blockNode"` // /dev/block/mmcblk0pX
	SizeBytes int64  `json:"sizeBytes"`
}

// AndroidIsRooted 测设备是否 root（用于决定是否显示"块级 dump"按钮）
func (a *App) AndroidIsRooted(serial string) (bool, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	return mtp.IsRooted(ctx, serial)
}

// AndroidListPartitions 列 root 设备 /dev/block/by-name/ 下的分区。
// 用户挑一个（一般是 userdata），然后 AndroidDumpPartitionAndScan 拿物理镜像。
func (a *App) AndroidListPartitions(serial string) ([]AndroidPartitionInfo, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	parts, err := mtp.ListPartitions(ctx, serial)
	if err != nil {
		return nil, err
	}
	out := make([]AndroidPartitionInfo, 0, len(parts))
	for _, p := range parts {
		out = append(out, AndroidPartitionInfo{
			Name: p.Name, BlockNode: p.BlockNode, SizeBytes: p.SizeBytes,
		})
	}
	return out, nil
}

// AndroidDumpPartitionAndScan dd 一个分区到本地 .img，然后扫这个 image。
// 长操作（128GB ~ 50 分钟），UI 应监听 mtp:dumpProgress 事件显示百分比。
func (a *App) AndroidDumpPartitionAndScan(serial, blockNode, outImgPath, mode string) error {
	if serial == "" || blockNode == "" || outImgPath == "" {
		return fmt.Errorf("serial/blockNode/outImgPath 不能为空")
	}
	if mode == "" {
		mode = string(types.ScanFull)
	}
	a.mu.Lock()
	if a.engine.IsScanning() {
		a.mu.Unlock()
		return fmt.Errorf("已有扫描任务正在进行")
	}
	a.mu.Unlock()

	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	if a.installing || a.mtpDumpCancel != nil {
		a.mu.Unlock()
		cancel()
		return errUpdateBusy
	}
	a.mtpDumpCancel = cancel
	a.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			a.mu.Lock()
			a.mtpDumpCancel = nil
			a.mu.Unlock()
		}()
		wailsRuntime.EventsEmit(a.ctx, "mtp:dumpStarted", map[string]string{
			"serial": serial, "block": blockNode, "out": outImgPath,
		})
		written, err := mtp.DumpPartition(ctx, serial, blockNode, outImgPath, func(w int64) {
			wailsRuntime.EventsEmit(a.ctx, "mtp:dumpProgress", w)
		})
		if err != nil {
			appLogger.Warn("Android 块级 dump 失败", "err", err, "written", written)
			wailsRuntime.EventsEmit(a.ctx, "mtp:dumpError", err.Error())
			return
		}
		wailsRuntime.EventsEmit(a.ctx, "mtp:dumpCompleted", map[string]any{
			"path": outImgPath, "bytes": written,
		})
		appLogger.Info("Android 块级 dump 完成，开始扫 image", "path", outImgPath, "bytes", written)
		// dump 完成后扫这个 image 文件 — Engine.StartScan 对 .img 原生支持
		if err := a.StartScan(outImgPath, mode); err != nil {
			a.emitEvent("scan:error", err.Error())
		}
	}()
	return nil
}

// CancelAndroidDump 取消进行中的 Android 块级 dump。
// adb shell dd 进程会被 ctx 取消（exec.CommandContext 自动 SIGKILL 子进程）。
func (a *App) CancelAndroidDump() error {
	a.mu.Lock()
	c := a.mtpDumpCancel
	a.mu.Unlock()
	if c == nil {
		return nil
	}
	c()
	appLogger.Info("用户取消 Android 块级 dump")
	return nil
}

// PTPStatus 给前端的 gphoto2 可用性
type PTPStatus struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
}

// PTPCheck 检测 gphoto2 装没装
func (a *App) PTPCheck() PTPStatus {
	if !mtp.Gphoto2Available() {
		return PTPStatus{Available: false}
	}
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
	defer cancel()
	return PTPStatus{Available: true, Version: mtp.Gphoto2Version(ctx)}
}

// PTPDeviceInfo 给前端的相机/PTP 设备描述
type PTPDeviceInfo struct {
	Model string `json:"model"`
	Port  string `json:"port"`
}

// PTPListDevices 列 gphoto2 自动发现的相机
func (a *App) PTPListDevices() ([]PTPDeviceInfo, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	devs, err := mtp.ListPTPDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PTPDeviceInfo, 0, len(devs))
	for _, d := range devs {
		out = append(out, PTPDeviceInfo{Model: d.Model, Port: d.Port})
	}
	return out, nil
}

// PTPPullAllAndScan 把相机所有照片拉到本地 destDir，然后扫
func (a *App) PTPPullAllAndScan(port, destDir, mode string) error {
	if port == "" || destDir == "" {
		return fmt.Errorf("port/destDir 不能为空")
	}
	if mode == "" {
		mode = string(types.ScanFull)
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	if a.installing || a.ptpPullCancel != nil {
		a.mu.Unlock()
		cancel()
		return errUpdateBusy
	}
	a.ptpPullCancel = cancel
	a.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			a.mu.Lock()
			a.ptpPullCancel = nil
			a.mu.Unlock()
		}()
		wailsRuntime.EventsEmit(a.ctx, "ptp:pullStarted", port)
		if err := mtp.PullPTPAll(ctx, port, destDir); err != nil {
			wailsRuntime.EventsEmit(a.ctx, "ptp:pullError", err.Error())
			return
		}
		wailsRuntime.EventsEmit(a.ctx, "ptp:pullCompleted", destDir)
		if err := a.enumerateLocalAsRecovered(destDir, "local-copy", mode); err != nil {
			a.emitEvent("scan:error", err.Error())
		}
	}()
	return nil
}

// CancelPTPPull 取消进行中的 PTP/gphoto2 相机 pull 任务。
func (a *App) CancelPTPPull() error {
	a.mu.Lock()
	c := a.ptpPullCancel
	a.mu.Unlock()
	if c == nil {
		return nil
	}
	c()
	appLogger.Info("用户取消 PTP pull")
	return nil
}

// IOSDirectStatus libimobiledevice 装没装
type IOSDirectStatus struct {
	Available bool `json:"available"`
}

// IOSDirectCheck 检测 idevice_id 是否在
func (a *App) IOSDirectCheck() IOSDirectStatus {
	return IOSDirectStatus{Available: mtp.LibIMobileDeviceAvailable()}
}

// IOSDeviceInfo 给前端的 iOS 设备
type IOSDeviceInfo struct {
	UDID    string `json:"udid"`
	Model   string `json:"model"`
	Name    string `json:"name"`
	IOSVer  string `json:"iosVer"`
	Trusted bool   `json:"trusted"`
}

// IOSListDevices 列 idevice_id -l
func (a *App) IOSListDevices() ([]IOSDeviceInfo, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	devs, err := mtp.ListIOSDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]IOSDeviceInfo, 0, len(devs))
	for _, d := range devs {
		out = append(out, IOSDeviceInfo{
			UDID: d.UDID, Model: d.Model, Name: d.Name,
			IOSVer: d.IOSVer, Trusted: d.Trusted,
		})
	}
	return out, nil
}

// IOSPair 触发 idevicepair pair（用户要在 iPhone 屏幕上点"信任"）
func (a *App) IOSPair(udid string) error {
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	return mtp.PairIOSDevice(ctx, udid)
}

// IOSTriggerBackupAndScan 触发系统级 iOS 备份到 destDir，然后用 ScanIOSBackup 扫
//
// 长操作（>30GB 数据可能 30 分钟）。UI 监听 ios:backupProgress / ios:backupCompleted。
func (a *App) IOSTriggerBackupAndScan(udid, destDir, password string) error {
	if udid == "" || len(udid) > 64 || strings.Trim(udid, "0123456789abcdefABCDEF-") != "" ||
		strings.HasPrefix(udid, "-") || !filepath.IsAbs(destDir) {
		return fmt.Errorf("请选择有效的设备标识和本地绝对目录")
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.mu.Lock()
	if a.iosBackupCancel != nil {
		a.mu.Unlock()
		cancel()
		return fmt.Errorf("已有 iOS 备份任务正在进行")
	}
	if a.installing || a.iosBackupCancel != nil {
		a.mu.Unlock()
		cancel()
		return errUpdateBusy
	}
	a.iosBackupCancel = cancel
	a.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			a.mu.Lock()
			a.iosBackupCancel = nil
			a.mu.Unlock()
		}()
		wailsRuntime.EventsEmit(a.ctx, "ios:backupStarted", udid)
		if err := mtp.TriggerIOSBackup(ctx, udid, destDir); err != nil {
			wailsRuntime.EventsEmit(a.ctx, "ios:backupError", err.Error())
			return
		}
		if ctx.Err() != nil {
			a.emitEvent("ios:backupError", ctx.Err().Error())
			return
		}
		if err := a.scanTriggeredIOSBackup(destDir, udid, password); err != nil {
			a.emitEvent("ios:backupError", err.Error())
		}
	}()
	return nil
}

// idevicebackup2 writes a device-specific subdirectory. Do not pick any
// other backup already present in the operator's destination.
func (a *App) scanTriggeredIOSBackup(destDir, udid, password string) error {
	root := filepath.Join(destDir, udid)
	if st, err := os.Lstat(root); err != nil || !st.IsDir() {
		return fmt.Errorf("找不到本次设备的备份目录")
	}
	if st, err := os.Lstat(filepath.Join(root, "Manifest.plist")); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("本次设备备份缺少 Manifest.plist")
	}
	if err := a.StartIOSBackupScan(root, password); err != nil {
		return fmt.Errorf("备份已保存，启动扫描失败: %w", err)
	}
	a.emitEvent("ios:backupCompleted", root)
	return nil
}

// CancelIOSBackup 取消进行中的 iOS 备份触发任务。
// idevicebackup2 子进程会被 ctx 取消（exec.CommandContext SIGKILL）。
// 注意：iOS 端可能仍在准备备份；下次接 USB 时 iPhone 会显示"未完成的备份"。
func (a *App) CancelIOSBackup() error {
	a.mu.Lock()
	c := a.iosBackupCancel
	a.mu.Unlock()
	if c == nil {
		return nil
	}
	c()
	appLogger.Info("用户取消 iOS 备份")
	return nil
}

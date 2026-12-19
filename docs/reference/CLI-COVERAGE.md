# 桌面功能和 CLI 对照

每一行给出一组桌面方法的实际入口或保留原因。表中命令前加 `data-recovery-cli`，后加 `--help` 查看参数。`capabilities` 输出本机 CLI 和受限 MCP 的独立清单。自动测试检查导出方法有且仅有一行、命令在帮助中存在。实机、授权及平台依赖仍需单独验收。

- “界面”含窗口操作、打开文件和原生选择器。自动化时请使用返回路径。
- “本机管理”保留在用户控制的桌面流程中。CLI 不自动更新桌面程序、提权、删除现有文件或读取内存中的密钥。`capabilities.desktopOnly` 会列出每个保留的方法。
- `local` 每次启动独立引擎，JSON 写标准输出，进度和诊断写标准错误。后台任务 ID 只用于原生扫盘。文件扫描、设备复制和外部采集默认在前台，Ctrl+C 取消。特殊来源的清单在 stdout，普通块设备的可恢复报告用 `scan` 或 `local parallel-scan` 生成。
- 带 `[--approve DIGEST]` 的 local 命令首次只返回预览。核对主机、设备、目录和动作，确认后原命令追加对应摘要。摘要校验请求参数，外部服务的实时状态仍可能变化。口令只通过 `--password-stdin` 和单行标准输入提供，不写入计划。CLI 本机工具不开放给 MCP。
- 多个来源用 JSON 字符串数组，Windows 路径中的反斜杠按 JSON 规则转义。偏移用不带前缀的十六进制。OCR 语言例如 `eng+chi_sim`。示例在已授权镜像上运行。

```sh
data-recovery-cli local system
data-recovery-cli local parallel-scan --sources '["disk-a.img","disk-b.img"]' --output new-reports --jobs 2 --mode quick
data-recovery-cli files report --report new-reports/scan-001.json --limit 20
data-recovery-cli local backup-plan --source /data/recovered --output /mnt/backup --hour 2
```

历史版本创建的无标记定时备份不会被自动接管，升级后请在系统计划任务中核实旧任务的镜像删除选项。新的备份保留目标中额外的文件。同名文件仍可能由新版本覆盖。

## 特殊来源的预览和恢复

`capabilities.localSessions` 列出可用命令。Android、iOS、RAID、SMB、NFS、加密卷和移动设备拉取支持可选的 `--session`。例如 `data-recovery-cli local android-scan --source /backup/device.ab --session`。不加开关时仍返回一份 JSON。会话使用同一进程和原来的读取器，进程退出就释放，不在磁盘上另存解锁信息。

对需要 `--approve` 的来源，先确认带 `--session` 的启动计划，再启动进程。若同时指定 `--password-stdin`，从可信本地管道先写一行口令，随后才写 JSON。每条请求和响应独占一行 UTF-8，以换行符结尾。请求含换行最多 64 KiB。每行最多等待 10 分钟。不要把口令交给模型。

收到 `status=ready` 后从 `result.scan.files` 中取得 ID，逐条发送所需操作。以下展示 Windows 路径的 JSON 写法。

```json
{"op":"preview","id":"实际文件 ID","maxBytes":4096}
{"op":"plan","ids":["实际文件 ID"],"output":"E:\\Recovered\\case-01"}
```

`preview` 返回 `base64`，最多 8 MiB。`plan` 仅预览 1 至 256 个选中文件和一个全新绝对目录。审核本次 `plan` 后，单独发送 `{"op":"recover","approval":"刚确认的 64 位摘要"}`。它绑定会话、计划、文件和目标父目录。再次规划会使此前的审批失效。执行一次恢复后进程退出。取消选择可发送 `{"op":"close"}` 或关闭输入。会话失败时保留已写出的部分文件，不能将退出码非零、`scanPartial=true`、`status=partial` 或低置信结果当作完整恢复。核对末行 `manifest`、`manifestSHA256` 和 `summary`。解压工具包后运行 `python scripts/verify-local.py CLI路径` 可在临时 RAID 镜像上验证通信和完整恢复。

## Windows 依赖安装

在支持 [WinGet](https://learn.microsoft.com/en-us/windows/package-manager/winget/install) 的电脑上，`local install-tool --tool adb` 或 `local install-tool --tool tesseract` 仅预览。核对软件包、协议、源、程序位置和参数，确认接受安装协议后才可在原命令追加 `--approve DIGEST`。这里使用顶层 `approval`。要求当前用户注册的 Microsoft 应用安装程序位于 `Program Files\WindowsApps`，签名可离线验证，[源信息](https://learn.microsoft.com/en-us/windows/package-manager/winget/source#export)符合预期。CLI 不接受第三方源或自由安装参数。取消和超时后需核实外部安装程序的实际状态。不要让模型代替操作者接受许可。

## 系统与设备

| CLI 或归属 | 桌面方法 | 操作和适用范围 |
|---|---|---|
| local system | GetAppVersion Platform IsAdmin | 版本、运行平台和当前权限 |
| drives | GetDrives | 枚举本机设备 |
| smart | QueryDiskHealth | 指定设备读取健康信息 |
| local space | GetFreeSpace IsSystemDrive | 空间及系统盘标记 |
| local validate-output | ValidateOutputDir | 对指定来源执行同盘保护检查 |
| local diagnostics | ExportDiagnosticBundle | 导出当前 CLI 诊断包，桌面进程内日志和会话仍由桌面端导出 |
| local update-check | CheckForUpdate | 仅配置了发布仓库的构建可查询 |
| local update-pending | GetPendingUpdate | 读取待更新状态 |
| 本机管理 | DownloadUpdate ApplyPendingUpdate CancelPendingUpdate ApplyIdleUpdate GetUpdateStatus GetUpdatePauseReason SetUpdateSettings RollbackUpdate ConfirmUpdateHealth | 管理桌面更新、查看当前进程暂停更新的原因 |
| local install-tool | InstallADBViaWinget InstallTesseractViaWinget | Windows 经预览与授权后使用 WinGet 安装 adb 或 tesseract。安装会联网、接受协议并可能触发系统授权。摘要绑定安装器、参数和包 ID，远端包版本可变 |
| 本机管理 | RequestAdminElevation OpenDiskPermissionSettings | 显式提权和系统权限设置 |
| 界面 | ConfirmExit MinimizeWindow | 桌面窗口生命周期 |
| 界面 | SelectDirectory SelectFile SelectImageFile SelectImageSavePath SelectOutputDir SelectAndroidBackup | CLI 使用显式路径参数，不弹出选择框 |
| 界面 | OpenFolder ShowInFolder OpenSurfaceReport OpenArchivedSurfaceImport | CLI 返回路径或报告，不启动关联应用 |

## 扫盘与定级

| CLI 或归属 | 桌面方法 | 操作和适用范围 |
|---|---|---|
| surface | CheckSurfaceOutput StartSurfaceTask | 执行前自动核对源盘和输出位置，支持前台读测、批量、断点和多轮，后台用 task-start |
| task-status | GetSurfaceTask | 指定原生批次查询进度 |
| task-pause | PauseSurfaceTask | 恢复用 task-resume |
| task-cancel | StopSurfaceTask | 后台读测请求取消，前台截图和导入用 Ctrl+C |
| local surface-result | LoadSurfaceReport | 读取报告，定性另用 grade 和 compare |
| local surface-history | ListSurfaceHistory | 使用 --dir 查看指定目录中的原生和导入记录 |
| local surface-locations | SurfaceReportLocations | 查询当前程序可识别的桌面、个人文档及程序目录 |
| local surface-illustrated | ExportSurfaceScreenshots | 指定单盘结果和截图，在 --dir 下创建带图副本 |
| local surface-plan | LoadSurfaceBatchPlan | 预览桌面可续扫的批次 |
| local surface-checkpoint | LoadSurfaceCheckpoint | 预览单盘断点 |
| surface-report | ExportSurfaceReport | 离线重建 HTML、PDF |
| surface-audit | AuditSurfaceBatch StopSurfaceAudit | 核查原生批次，Ctrl+C 取消 |
| surface-import | StartSurfaceImport | 导入第三方原件，可用 --attach 明确关联 |
| surface-capture | ListSurfaceCaptureWindows PreviewSurfaceCapture StartSurfaceCapture | Windows 用 --list-windows 查找窗口，先预览再审批，支持等待指定的新导出文件 |
| surface-verify | VerifySurfaceImport | 可选 --capture 和 --receipt-sha256 联合核验 |

## 文件扫描、恢复与取证

| CLI 或归属 | 桌面方法 | 操作和适用范围 |
|---|---|---|
| scan | StartScan StartScanWithOptions StopScan GetBadSectors | Ctrl+C 取消，报告附诊断计数和坏区 |
| files report | GetScanResults | 离线分页查看 |
| files preview | ReadFilePreview PreviewImage | 按来源和 ID 限量预览，支持生成缩略图 |
| local photo-repair | RepairImage | 验证已导出的图片并另存可解码的修复副本 |
| files session | LoadLastSession RestoreLastSession | 显式选择断点，供 CLI 查看和预览，不更改桌面内存 |
| scan-resume | ResumeLastScan | 新输出和检查点目录，沿用已有进度 |
| 本机管理 | DiscardSession | 删除桌面上次会话 |
| local parallel-scan | ParallelScanDrives StartParallelScanDrives CancelParallelScan | 并行文件扫描，每盘一个可恢复报告，Ctrl+C 取消 |
| recover | StartRecovery StartRecoveryEx StartRecoveryWithOptions StartRecoveryTask StopRecovery StopRecoveryTask | 按过滤器恢复，Ctrl+C 取消，需指定 ID 时用 wish recover |
| recover | GetRecoveryTask | 前台进度写入标准错误，结束返回 JSON，无法跨进程查询桌面任务 |
| files recovery-report | GetLastRecoveryRecords ExportRecoveryReport | 从恢复清单分页读取或导出 CSV |
| files retry | RetryFailedRecovery | 校验可信回执后仅重试符合条件的记录 |
| clone | DumpDisk CancelDiskDump | 独占输出，Ctrl+C 取消 |
| local duplicates | FindDuplicateImages CancelFindDuplicateImages | 查找相似图，Ctrl+C 取消 |
| 本机管理 | DeleteFile | 删除重复图需要用户明确选择 |
| files timeline | ExportTimeline | 导出事件时间线 |
| files dfxml | ExportDFXML | 导出 DFXML |
| evidence | BuildCustody | 从恢复清单生成取证包 |
| evidence-verify | VerifyCustody | 核验取证包 |
| local nsrl | LoadNSRLDatabase IsKnownBenign | 指定离线数据库和单个 SHA-256 |
| local virustotal | LookupVirusTotal | 经审批只发送哈希，凭据用 DR_VT_API_KEY |

## 磁盘结构、阵列和卷

| CLI 或归属 | 桌面方法 | 操作和适用范围 |
|---|---|---|
| local encrypted-volumes | ScanEncryptedVolumes | 列出文件系统和加密信息 |
| local protectors | SummarizeBitLockerProtectors | 读取指定偏移的保护器摘要 |
| local bitlocker-scan | UnlockBitLockerAndScan | 用户提供单个恢复密钥 |
| 本机管理 | UnlockBitLockerWithMemoryImage | 不向 CLI、AI 或 MCP 开放内存密钥提取 |
| local veracrypt-scan | UnlockVeraCryptAndScan UnlockVeraCryptAndScanWithPIM UnlockVeraCryptSystemEncryptionAndScan UnlockVeraCryptAutoAndScan | 普通、系统或自动卷类型，可指定 PIM |
| local luks-scan | UnlockLUKSAndScan | 用户提供口令 |
| local filevault-scan | UnlockFileVaultVolume | 指定 UUID、盐值和迭代次数后扫描 |
| local raid-detect | DetectRAIDArrays | 阵列识别 |
| local raid-scan | StartRAIDScan | 显式成员次序与条带大小 |
| local bitlocker-scan | GetEncryptedReaderCacheStats | 缓存统计随 local 加密扫描结果返回，桌面可在任务运行中查询 |
| local gpt | RecoverGPTPartitions | 只读重建候选分区，不写盘 |
| local sed | QuerySEDStatus | 读取设备状态 |
| local apfs-snapshots | ListAPFSSnapshots | 列出快照 |
| local shadows | ListShadowCopies | Windows 卷影副本 |

## 备份、移动设备与网络存储

| CLI 或归属 | 桌面方法 | 操作和适用范围 |
|---|---|---|
| local backup-plan | BackupInstallCommand | 预览计划脚本 |
| local backup-schedule | ScheduleBackup | 预览并审批每天的保留式备份 |
| local backup-unschedule | UnscheduleBackup | 只管理带本应用标记的任务 |
| local cloud-roots | DiscoverCloudSyncRoots | 本地同步目录 |
| local cloud-backups | ScanCloudForBackups | 同步目录中的备份 |
| local ios-backups | DiscoverIOSBackups | 发现本机备份 |
| local ios-scan | StartIOSBackupScan StopIOSBackupScan | 扫描指定备份，Ctrl+C 取消 |
| local android-inspect | InspectAndroidBackup | 备份元数据 |
| local android-scan | StartAndroidBackupScan StopAndroidBackupScan | 扫描指定备份，Ctrl+C 取消 |
| local mobile-status | MTPCheck PTPCheck IOSDirectCheck | 检查 adb、gphoto2、libimobiledevice |
| local mtp-devices | MTPListDevices | 列出已连接设备 |
| local mtp-pull | MTPPullDirectoryAndScan CancelMTPPull | 指定设备和目录复制后建索引，Ctrl+C 取消 |
| local android-rooted | AndroidIsRooted | 查询已授权设备的现有权限 |
| local android-partitions | AndroidListPartitions | 列出可访问分区 |
| local android-image | AndroidDumpPartitionAndScan CancelAndroidDump | 仅指定设备已列出分区，写新镜像并扫描，Ctrl+C 取消 |
| local ptp-devices | PTPListDevices | 列出相机 |
| local ptp-pull | PTPPullAllAndScan CancelPTPPull | USB 复制后建索引，Ctrl+C 取消 |
| local ios-devices | IOSListDevices | 列出已连接设备 |
| local ios-pair | IOSPair | 配对仍需在设备上确认 |
| local ios-backup | IOSTriggerBackupAndScan CancelIOSBackup | 指定设备备份后建索引，Ctrl+C 取消 |
| local mount-advice | SuggestNetworkMount | 返回挂载建议，不执行命令 |
| local mounted-images | FindMountedRemoteImages | 查找已挂载卷的磁盘镜像 |
| local nas-discover | DiscoverNASServices | 限时发现局域网存储服务 |
| local smb-shares | SMBListShares | 列出指定主机的共享 |
| local smb-scan | StartSMBScan StopNASScan | 单个明确的共享，Ctrl+C 取消 |
| local nfs-exports | NFSListExports | 列出指定主机的导出 |
| local nfs-scan | StartNFSScan | 单个明确的导出，Ctrl+C 取消 |

## 文字识别与存储助手

| CLI 或归属 | 桌面方法 | 操作和适用范围 |
|---|---|---|
| local ocr-status | OCRStatus | 检查 Tesseract |
| local ocr-languages | OCRListLanguages | 语言包列表 |
| local ocr-download | OCRDownloadLanguage | 审批后下载单个语言包 |
| local ocr-remove | OCRDeleteLanguage | 审批后删除指定可选语言包 |
| local ocr-image | OCRImage | 识别图片 |
| local ocr-search | OCRSearch | 匹配指定图片列表 |
| local ocr-directory | OCRSearchDirectory OCRCancelSearch | 目录检索，Ctrl+C 取消 |
| wish plan | PlanWish | 自然语言转结构化计划 |
| wish find | FindWish | 查找候选文件 |
| wish content | CheckWishContent | 核对候选内容，--ocr 可选 |
| wish recover | RecoverWish | 按确认的 ID 恢复 |
| wish storage | InspectWish InspectWishParts WishFiles | 清单含完整 cold 数组 |
| wish archive | ArchiveWish | 加密分片 |
| wish verify | VerifyWishArchive | 验证分片 |
| wish restore | PrepareWishRestore RestoreWishArchive | 指定不存在的输出目录 |
| wish | StopWish | 前台任务用 Ctrl+C 取消 |

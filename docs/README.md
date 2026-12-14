# 数据恢复大师文档

找回误删文件时，从[文件扫描与恢复](recovery/CLI-RECOVERY.md)开始。判断硬盘能否继续使用时，从[只读检测与定级](diagnostics/DISK-SURFACE.md)开始。两种扫描的目标和报告不同。

示例中的命令以仓库根目录或 CLI 解压目录为起点。恢复文件、报告和镜像请保存到另一块物理盘。

## 文件恢复

| 要做的事 | 操作指南 |
| --- | --- |
| 找回误删文件、从镜像恢复或断点续扫 | [选择扫描模式、保存结果与恢复文件](recovery/CLI-RECOVERY.md) |
| 从多个同名文件中找到目标 | [按正文或 OCR 复核候选](recovery/CONTENT-SEARCH.md) |
| 排查 U 盘或移动硬盘扫描缓慢 | [扫描速度诊断](recovery/SLOW_SCAN_GUIDE.md) |
| 交付恢复结果并让接收方独立验证 | [取证导出与校验](recovery/RECOVERY-EVIDENCE.md) |

## 硬盘检测与报告

1. [批量只读检测、定级与报告](diagnostics/DISK-SURFACE.md)涵盖桌面入口、CLI 后台任务、续扫和 MCP 调用。
2. 使用 HD Tune 或 Victoria 时，可在 Windows 上[连续采集窗口](diagnostics/DISK-CAPTURE.md)，也可直接[导入已有日志和截图](diagnostics/DISK-IMPORT.md)。
3. 复核本工具生成的批次时，请按[原生报告和逐块日志核验](diagnostics/NATIVE-AUDIT.md)操作。

需要 AI 执行检测时，可使用 [disk-surface 技能](../.agents/skills/disk-surface/SKILL.md)。

## 存储助手与归档

- [存储助手](storage/WISH.md)涵盖自然语言检索、负载观测、扩容规划和 MCP 配置。AI 操作步骤见 [storage-wish 技能](../.agents/skills/storage-wish/SKILL.md)。
- [本地盘点、加密分片与还原](storage/STORAGE-ARCHIVE.md)介绍如何筛选冷数据、生成三份分片并验证还原。
- [云端发布与取回](storage/CLOUD-PUBLISH.md)介绍如何通过 WebDAV 或 AWS S3 上传、续传和校验。

## 升级与发布

| 使用场景 | 文档 |
| --- | --- |
| 安装、迁移、设置自动更新 | [桌面端与 CLI 更新手册](updates/UPDATES.md) |
| 排查下载、安装或启动失败 | [更新包与差分下载](updates/UPDATER-PAYLOAD.md) · [安装确认与回退](updates/UPDATER-INSTALL.md) |
| 维护发行密钥与平台证书 | [发行签名与手动灰度](updates/SIGNING.md) · [Windows 签名与 macOS 公证](updates/RELEASE-SIGNING.md) |
| 部署灰度服务、调整比例或撤回版本 | [更新控制服务](updates/UPDATER-CONTROL.md) |

## 功能参考

- [桌面功能与 CLI 命令对照](reference/CLI-COVERAGE.md)
- [产品功能清单与历史验收记录](reference/FEATURE_INVENTORY.md)
- [已知限制与待验证项](reference/UNIMPLEMENTED.md)

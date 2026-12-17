# 桌面端与 CLI 更新手册

## 从 v2.10.0 或更早版本迁移

旧版没有新安装器和启动确认协议。第一次请手动使用新版本发行包。退出旧版，按 [签名流程](SIGNING.md) 用独立确认的发行公钥验签并核对下载文件摘要。Windows 使用对应架构的 `pc` 版 EXE，macOS 将 `mac` 版的整个应用移入可写的应用目录，Linux 解开 `gnu` 版压缩包。CLI 解开同平台的 `disk-cli` 包。建议保留一份旧安装副本。旧的 `update.pending` 不会导入。

桌面端启动时默认使用普通用户权限。读取物理盘时，可在首页主动请求管理员权限。必须沿用启动即请求权限的部署可设 `DATA_RECOVERY_AUTO_ELEVATE=1`。更新助手不主动提权。通过包管理器安装、只读介质、系统目录和当前用户不可写的位置，请使用原安装渠道升级。

## macOS 安装、授权和代理

1. 首次安装用对应芯片的 DMG，将应用拖到 Applications（应用程序）。如果当前用户没有写入权限，可用个人的 `~/Applications`。退出原实例，推出 DMG，双击已复制的应用。旧版 ZIP 解压后同样移动整个应用。
2. 若显示“请先安装应用”，当前进程运行于临时隔离路径或只读映像中。退出后在访达里移动应用再打开。受限会话不会修改个人更新目录。若普通会话提示目录校验失败，请保留现有记录并从发行页手动安装，不要递归更改权限或移除系统隔离标记。
3. 文件模式可以使用镜像。应用通过 IOMedia 读取设备清单，打开首页不会逐个试读原始设备。“完全磁盘访问权限”由 macOS 管理，应用侧边栏标明当前进程的运行模式。需要读取物理盘时再申请管理员权限。macOS 和 Linux 的 root 会话会暂停桌面更新，退出后用普通用户打开即可恢复。
4. Mac 桌面发行版的更新请求按目标读取系统手动代理，支持 HTTP 隧道和 SOCKS5，并尊重 `HTTPS_PROXY` 与 `NO_PROXY`。仅配置 PAC 脚本且无法确定线路时，本次检查会停止。可在启动环境中显式指定 `HTTPS_PROXY`。应用不写入系统网络配置。
5. 排查 VPN 仍连接但无法访问网页的情况时，先退出应用，在终端运行以下命令对照。此开关只影响本次启动，仍可手动检查更新。若问题持续，记录是否发生在提权重启、手动检查更新或访问 NAS 后。

```sh
DATA_RECOVERY_NO_AUTO_UPDATE=1 /Applications/data-recovery.app/Contents/MacOS/DataRecovery
```

## 桌面默认更新策略

在「关于软件」中可手动检查版本、查看上次安装结果，并在有可用版本时回退。桌面不再显示渠道、模式、安装 ID、统计开关和检查间隔的设置表单。已有配置继续生效。首次启动使用构建指定的渠道和 `silent` 模式，默认每 360 分钟检查一次，启动约 8 秒后进行后台检查，支持 15 分钟至 7 天的间隔。新版本安装前会再次联网核验当前策略。服务不可用会推迟安装。

| 模式 | 行为 |
| --- | --- |
| `off` | 仅手动检查和安装 |
| `notify` | 定时检查并显示可用版本 |
| `download` | 后台下载并验证，等待用户安装 |
| `silent` | 后台下载，下次启动时安装，桌面默认值 |
| `idle` | 同时允许在应用窗口连续 15 分钟无输入且没有受保护任务时安装 |

空闲依据本应用内的输入事件。正在扫盘、扫描、恢复、创建镜像、导入、核验、执行存储助手任务等工作时，应用推迟安装。选择其他渠道会清除待安装选择。取消下载或放弃待安装包后，自动检查跳过该版本，仍可手动重试。启动确认失败的同一版本不会反复自动安装。

安装助手被中断或替换前安装失败时，程序会检查安装锁是否释放。仍在运行的助手不会被抢占。原版本可对同一目标自动重试两次，分别至少等待 5 分钟、30 分钟，实际时机取决于检查间隔、启动或空闲设置及 CLI 调度。等待期间自动检查可返回 `retry_wait`，保留仍匹配当前策略的下载包。每次重试均重新联网核验签名和策略。重试用尽、已自动还原或还原失败的版本会停止自动尝试。排除故障后可从「关于」手动检查，CLI 可执行 `update upgrade --yes`。

`DATA_RECOVERY_NO_AUTO_UPDATE=1` 禁用自动检查、自动安装和统计上报。手动检查和手动安装仍可用。未注入发布渠道和受信公钥的开发构建没有在线升级能力。

## CLI 自升级

普通扫描、恢复、后台任务和 MCP 调用不会自行更新，也不会重放用户命令。`update` 只管理当前 CLI 可执行文件。`local update-check` 和 `local update-pending` 可查询桌面端。两种产品分别保存设置、分组、版本和缓存。自升级不改写用户已编辑的技能、脚本和文档，更新附带资料请另取完整压缩包。

```sh
data-recovery-cli update status
data-recovery-cli update check
data-recovery-cli update configure --channel stable --mode download --interval 360 --yes
data-recovery-cli update download --yes
data-recovery-cli update verify
data-recovery-cli update apply --yes
```

`check` 返回 `hasUpdate`、`reason`、`required`、`rollback`、渠道和策略序号。`download` 与 `upgrade` 可加 `--version vX.Y.Z` 固定预期目标。只接受当前渠道签名指定的版本。`verify` 在本机复核待安装包，安装时仍重新检查在线策略。

```sh
data-recovery-cli update upgrade --yes
data-recovery-cli update cancel --yes
data-recovery-cli update rollback --yes
data-recovery-cli update configure --mode silent --interval 60 --yes
data-recovery-cli update auto --yes
```

以上命令是独立操作。`upgrade` 直接执行下载和安装派发。`cancel` 放弃已暂存的版本。前台下载可用 Ctrl+C 取消。`rollback` 优先使用本机可复验的上一版签名缓存。首次升级没有历史包时，可从已配置的 GitHub 发布仓库取回紧邻的上一版本，要求切至原渠道、联网核对策略、发行签名和整包摘要。撤回的版本和低于已知最低版本的包不可用于手动回退。启动异常自动还原独立于这些缓存。

安装派发成功时返回 `dispatched=true`，CLI 随后退出。独立助手完成替换和自检。等几秒后再次调用 `update status` 核对 `version` 和 `lastInstall.status`。替换期间新进程可能遇到安装锁，请等待。CLI 成功时标准输出为 JSON，退出码 0。命令用法错误返回 2，执行失败返回 1，取消返回 130。

### 计划调度

CLI 默认 `off`。在系统计划任务、cron 或 CI 维护窗口中定时运行 `update auto --yes`，每次只执行一轮。调用频率高于检查间隔时返回 `not_due`。仅 `silent` 和 `idle` 自动安装，CLI 由调度方选择空闲维护窗口。示例为每 15 分钟触发一次的用户级 crontab，请替换为实际绝对路径。

```text
*/15 * * * * /opt/my-tools/data-recovery-cli update auto --yes
```

自动化程序读取 `capabilities.update` 发现子命令。升级前展示版本、发布页和渠道，只有得到用户授权后才能添加 `--yes`。不在扫描命令或 MCP 请求中隐式升级，也不从报告或模型输出中解析任意可执行文件地址。

## 渠道和灰度发布

- `stable` 使用正式版本，`beta` 使用测试版和候选版，`canary` 使用金丝雀版。切换到版本较低的渠道不会自行降级。
- 每个产品在本地生成独立随机 ID。按 ID 和渠道算出 0 至 99 的固定分组。灰度 5% 时只有 0 至 4 组获得普通更新。控制服务还可指定允许和拒绝的 ID。名单包含在渠道清单内，请仅使用获准公开的随机 ID。
- 暂停、拒绝名单和已撤销目标优先。低于最低版本或当前版本被撤销时，必需更新可越过普通分组和用户跳过记录。只有当前版本被明确撤销时，策略才允许自动降级到指定的已签名安全版。必需更新依然遵守用户模式、离线和任务保护，不强行结束工作或锁定数据访问。
- 默认使用 GitHub 上的 `updates-stable`、`updates-beta`、`updates-canary` 预发布项。仓库变量 `UPDATE_INITIAL_ROLLOUT` 指定首发比例，默认 100。通过 GitHub Actions 的 `Signed update policy` 调整比例、暂停、恢复、撤回或回退，需提供当前清单的准确序号。正式发布和静态策略操作见 [SIGNING.md](SIGNING.md)。静态渠道无需部署服务器，没有自动统计或自动扩量。
- 动态灰度需先部署 [控制服务](UPDATER-CONTROL.md)，在构建时成对注入 `UPDATE_CONTROL_URL` 和 `UPDATE_CONTROL_PUBKEY_B64`，并用 `update-control publish` 导入新发布的原始签名清单。客户端固定控制公钥与发行公钥，控制服务故障时不绕过灰度策略。可先下发 1%，按样本数、失败率和观察期决定扩量、暂停或回退。没有充足样本时不自动扩量。
- 结果上报默认关闭。受控构建的 CLI 可执行 `update configure --telemetry=true --yes`。使用单次票据报告产品、渠道、版本、策略序号、随机事件 ID 和结果枚举。不会上传安装 ID、错误文本、路径或扫描数据。CLI 可用 `update flush --yes` 发送未提交的结果。服务端仍应限制流量，匿名事件不能证明唯一用户数。

## 核验与故障诊断

安装状态在系统用户配置目录的 `data-recovery/updates-v2/{desktop,cli}`。更新日志位于 `data-recovery/update_audit.log`。`rolled-back` 表示启动失败后已还原。遇到 `rollback-failed` 时保留安装目录及其旁边的 `.dr-update-*`，使用已核验的发行包手动恢复。详情见 [安装与启动确认](UPDATER-INSTALL.md) 和 [差分下载与解包](UPDATER-PAYLOAD.md)。

```sh
go test -count=1 ./internal/updater ./internal/updatecontrol ./cmd/update-control ./cmd/update-manifest
go test -count=1 -run TestCLIUpgradeLifecycle -v ./cmd/data-recovery-cli
go build -o ./update-control ./cmd/update-control
python3 deploy/update-control/smoke.py --binary ./update-control
```

集成测试只使用临时目录、临时签名密钥和回环地址上的控制服务。测试预置两份真实 CLI 压缩包，验证暂停、自动安装、结果上报、撤销回退和错误版本启动还原。下载、断点续传和差分由独立传输测试覆盖。


在有图形桌面的测试机上运行 `python3 scripts/verify-desktop-updater.py <桌面可执行文件> --version <构建版本>`，脚本用临时用户目录启动一个测试窗口，核对 React 挂载后的健康确认和 5 秒观察期，在测试结束时关闭该子进程。开发版本默认使用 `dev`。Windows 传入 EXE 路径，macOS 传入应用内的 `Contents/MacOS/DataRecovery` 路径。

# 硬盘只读检测、批量定级与报告

桌面版从侧栏 **扫盘与定级** 进入，也可从 **本地硬盘** 或命令面板搜索。选择镜像或设备、输出父目录，按需加入多个来源。界面提供速度曲线、响应分布图、异常位置、SMART 和分级依据。支持载入断点及查看历史报告。桌面与 CLI 使用相同的 Go 扫描引擎、批次调度及判定规则。

`surface` 检测所选来源能否读通。`scan` 搜索可恢复的文件。文件恢复、克隆、BitLocker 和 USN 详见 [CLI-RECOVERY.md](../recovery/CLI-RECOVERY.md)，取证校验见 [RECOVERY-EVIDENCE.md](../recovery/RECOVERY-EVIDENCE.md)。

## 在桌面上检测和查看历史记录

- 选择物理磁盘会检查整块盘，选择盘符只检查该分区。选择镜像会读之前克隆的文件，无法据此评定原盘健康。硬盘反复掉线、有异响或资料待抢救时，先停止检测。
- 勾选 **批量检测** 后，直接勾选 2–64 个来源。按需添加镜像。程序只查询已选设备。Windows 桌面版优先核对序列号，缺少序列号时可使用系统提供的稳定硬件标识。随机标识、盘符和磁盘编号不能用于替代。标识缺失、重复或提示严重风险时，先处理对应行的问题。批次默认逐盘运行，可调整并发数。不要同时选择物理盘和它的分区。
- 缺少 SMART 时，如果未勾选 **缺少 SMART 时停止**，仍可进行只读检测，查看读速和错误。缺少完整健康证据时无法给出合格结论。CLI 和 MCP 的授权要求不变。
- 默认保存到桌面，找不到桌面时优先使用个人文档。可切换到个人文档、安装目录或其他目录，程序会记住选择。保存位置要可写，并与所有被测实体盘分离。每次任务新建子目录。
- **查看历史报告** 按保存时间列出指定目录的读测结果、导入报告和带图副本。用 **查找旧目录** 切换到其他保存位置，或直接打开旧的 `result.json`。记录按目录读取，移动文件后请重新选目录。核验外部归档需有导入时留存的摘要。
- 单盘中断时，选 **载入断点**，打开编号目录中的 `progress.json`，重新选择原盘和保存位置。整批中断时，选 **载入原批次**，选择含 `plan.json` 的目录并逐项核对。

### 让报告包含第三方截图

单盘检测勾选 **附上 HD Tune / Victoria 截图**，点击开始后选择同一块盘的 1–8 张静态 PNG 或 JPEG，取消选择则不启动。截图总计最多 32 Mi 像素，单张不超过 16 MiB 和 16 Mi 像素。完成后打开 `report-with-screenshots.html` 或同名 PDF。内置扫盘不启动第三方工具。已有检测结果可用 **添加截图并另存**，批量结果按盘分别添加，避免错配。图片经解码后重新编码，报告附原件 SHA-256，原始图片请自行保留。附图由用户指定，不参与定级。原生核验检查原版报告和日志，带图副本不在原生核验范围内。

在 **查看历史报告** 中点 **查看详情**，再选 **导出 HTML** 或 **导出 PDF**。请将 `result.json` 和 `report-with-screenshots.html` 保留在同一目录。导出会读取带图 HTML 内的图片，重新解码并核对生成内容。若结果、图片或模板不匹配，导出会提示重新选图。只保留 `result.json` 时无法找回附图。也可用 **选图另存** 指定其他截图，原报告不变。

已有第三方截图或日志可用 **导入 HD Tune / Victoria** 单独出报告。要采集正在运行的 Windows 软件，请用 [连续截图并生成报告](DISK-CAPTURE.md)，先确认窗口和设备。

CLI 也支持离线查找记录和补图。使用绝对路径，`--dir` 指定已存在的父目录。补图命令返回新建的子目录，不重新读盘。

```sh
data-recovery-cli local surface-locations
data-recovery-cli local surface-history --dir /reports
data-recovery-cli local surface-illustrated --source /reports/batch/001/result.json --screenshots '["/exports/hd.png"]' --dir /reports --pdf
```

## 给 AI 的一句话

> 使用 $disk-surface，只检测我指定的两份镜像 a.img 和 b.img。保存每块读测数据、异常、SMART 可用性和分级依据，为每份镜像和整批生成 PDF。检查报告是否齐全，导出失败时用已保存的 JSON 离线重建，最后按来源汇总。

AI 需要能够运行本机程序，或接入下文的 MCP 服务。仓库提供 [disk-surface 技能](../../.agents/skills/disk-surface/SKILL.md)。用户指定设备前，不会因为枚举到设备就自动启动检测。

## 快速验证

仓库根目录运行 `make cli`。macOS 或 Linux 上安装 zip、unzip 后，`make cli-package TARGET_OS=windows TARGET_ARCH=amd64` 可生成含技能和调用文档的 Windows x64 压缩包。Windows 可用 `go build -o data-recovery-cli.exe ./cmd/data-recovery-cli` 或解压命令行工具包。下文用 `data-recovery-cli` 指代实际可执行路径。选项放在所有输入路径之前，带空格的路径用引号。

```sh
build/bin/data-recovery-cli capabilities
build/bin/data-recovery-cli surface --output ./batch-01 --jobs 2 --pdf ./a.img ./b.img
build/bin/data-recovery-cli grade ./batch-01/001/result.json ./batch-01/002/result.json
build/bin/data-recovery-cli surface-report --output ./reprint-01 --pdf ./batch-01/001/result.json ./batch-01/002/result.json
```

`--output` 必须是尚不存在的新目录，输出与所有被测实体盘分离。每次批次、续扫、离线导出均使用新目录。PDF 依赖已安装的 Chrome、Chromium 或 Edge。导出失败时保留 JSON 和 HTML，可换普通用户环境离线补打。`surface-report` 只接受本项目的原生结果文件。HD Tune 或 Victoria 的文本、CSV 和 JSON 使用 [`surface-import`](DISK-IMPORT.md) 导入，保存原件、SHA-256 和汇总，可同时传入原生结果做身份核对。两个离线命令都不会打开记录中提到的设备。

## Windows 实盘批次示例

`drives` 用 [QueryDosDeviceW](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-querydosdevicew) 列出实际存在的物理盘号，支持不连续编号和 15 以上的编号。系统能提供[设备描述](https://learn.microsoft.com/en-us/windows/win32/api/winioctl/ns-winioctl-storage_device_descriptor)时，名称包含型号与可识别的总线类型。USB 接口与介质是否可移除分开判断。受权限、设备状态和驱动影响，可能只取得部分元数据。

仅将示例中的盘号、序列号和报告路径替换为已确认的目标。实体设备访问可能需要系统授权。同一实体盘只传一个路径。读测过程中不要更换源盘和输出挂载点。设备异响、反复掉线或数据待抢救时不要启动压力读测。

```powershell
.\data-recovery-cli.exe drives
.\data-recovery-cli.exe smart '\\.\PhysicalDrive2'
.\data-recovery-cli.exe smart '\\.\PhysicalDrive3'
.\data-recovery-cli.exe task-start --output 'E:\Reports\batch-01' --pdf --require-smart --serial 'SN_A' --serial 'SN_B' '\\.\PhysicalDrive2' '\\.\PhysicalDrive3'
.\data-recovery-cli.exe task-status 'E:\Reports\batch-01'
```

macOS 可用 `/dev/rdiskN`，Linux 可用 `/dev/sdX`。实体盘批量检测逐盘传入 `--serial`，顺序与设备一致。单盘也建议指定。CLI 实盘与镜像分开成批。序列号不匹配或无法获取时，带序列号的任务拒绝读取。单盘 CLI 未要求 SMART 时允许在缺少数据的情况下读取，不能因此判合格。

## 任务控制和断点

AI 可用 `task-wait --id TASK_ID --timeout 12h BATCH_DIR` 等待已启动的任务。`TASK_ID` 来自 `task-start` 返回值，避免同名目录换成另一批后误判。超时或 Ctrl+C 仅结束等待，原任务继续。退出码为零表示批次进入 `complete`。其他状态应读取 JSON 并检查任务，禁止盲目重启。`--timeout` 允许 1 秒到 720 小时，默认 12 小时。MCP 对应 `task_wait`，例如 `{"batch":"scan-01","taskId":"实际任务ID","seconds":5}`，单次上限 15 秒，未结束时继续返回当前状态。

```sh
data-recovery-cli task-start --output reports/run-01 --mode full --pdf a.img
data-recovery-cli task-list reports
data-recovery-cli task-status reports/run-01
data-recovery-cli task-pause reports/run-01
data-recovery-cli task-resume reports/run-01
data-recovery-cli task-cancel reports/run-01
data-recovery-cli task-start --output reports/run-02 --resume-from reports/run-01/001/progress.json --pdf a.img
```

- `surface` 前台运行。`task-start` 使用相同参数，创建独立子进程。启动成功只表示已创建批次，请查询到终态。任务记录在输出目录，不使用常驻服务。`task-list` 只查指定父目录的直接子目录。
- `task-pause` 和 `task-resume` 控制仍在运行的进程，在块边界生效。`task-cancel` 中止整批。收到 `accepted` 后继续轮询。任务状态有 `running`、`paused`、`complete`、`cancelled`、`failed`，心跳超过 20 秒提示 `stale`，需核实原进程是否退出。
- 前台中断用 Ctrl+C 并等待落盘。对已退出进程留下的未完成断点，保留原目录、`.surface.lock` 和原始日志，使用 `--resume-from` 逐盘续到新目录。不要直接编辑断点。活动任务的独占锁阻止重复续扫。强制退出可能重读自上次保存后的少量块。读错、短读和深度复测失败会立即更新断点。异常退出后还会核查该轮异常日志，日志出现读错、缺失、损坏或超过 64 MiB 时阻止自动重读该项。
- 续扫沿用原配置，必须显式给出同一来源。校验来源路径、容量、扇区大小及设备序列号或镜像采样指纹。采样无法证明未采样内容不变。无序列号的实体盘不续扫。读错达到上限、设备健康告警、失败或已完成的读测不盲目重试。

### 整批恢复

```sh
data-recovery-cli task-start --output reports/round-2 --resume-batch reports/round-1 --pdf a.img b.img
data-recovery-cli task-status reports/round-2
```

保留旧批次的 `plan.json`、`task.json`、隐藏目录、各盘快照和日志。确认前一次进程退出后，按原顺序重新指定**全部**来源，实盘也要按原顺序再次给出 `--serial`。可选 `--jobs` 和 `--pdf`，其他读测参数沿用原计划。程序校验计划摘要、目录锁、来源与身份。旧版本缺少计划文件时使用逐盘 `--resume-from`。

`index.json` 中的 `disposition` 将已完成并沿用的记录标为 `reused`，接着安全断点执行的标为 `resumed`，原来排队、此次新测的标为 `pending`，有读错、失败或健康风险而未重试的标为 `blocked`。原日志留在原目录，请连同新目录归档。多次中断时从最近的批次续扫。桌面端在“扫盘与定级”载入原批次并逐项确认。

## 扫描参数

| 参数 | 默认 | 行为 |
|---|---|---|
| `--mode` | `full` | `quick` 最多读取前 1 GiB。`full` 全范围顺序读取。`random` 伪随机排列完整块，每块一次，短尾最后读。`deep` 全读并复测异常区域 |
| `--jobs` | 1 | 1–8 路并发。CLI 每批最多 1024 个输入，桌面版最多 64 个。共享总线可能影响速度 |
| `--passes` | 1 | 1–5 轮。设备多轮需要序列号。读错、风险或取消后停止该盘后续轮次 |
| `--id` | HDD | 按输入顺序编号，目录为 001、002 等 |
| `--block-kib` | 1024 | 4–16384 KiB，4 KiB 的整数倍 |
| `--limit-bytes` | 0 | 正数限制起始读取范围。实体设备按扇区对齐 |
| `--timeout` | 10s | 打开及每次读取超时。单块超时停止该盘 |
| `--max-errors` | 16 | 累计读错达到上限停止，掉盘立即停止 |
| `--smart-interval` | 1m | 读测中巡检周期，至少 1s。另有读测前后快照 |
| `--require-smart` | 关闭 | 启用后缺少 SMART 也停止。关键 SMART 告警、序列号变化、已取得的 SMART 丢失或温度达到 60°C 均触发保护 |
| `--policy` | 内置 | 指定分级规则 JSON，记录在结果中 |
| `--pdf` | 关闭 | 在 HTML 基础上导出逐盘和批次 PDF |

深度模式保留首轮异常，按读取顺序对最先记录的 64 处错误或 ≥1 秒的块做精细复测，通常按 64 KiB 切分，不超过原块大小，总计最多 512 次子读取。复测发生读错即停止。测量受缓存、文件系统、转接桥和并发影响。镜像模式会核对文件样本。读错块数不能换算为物理坏扇区数。本工具不执行写入、擦除、重映射或厂商自检。

## 定级和对比

```sh
data-recovery-cli surface --mode deep --passes 2 --policy policy.json --output inspection a.img
data-recovery-cli compare inspection/001/pass-01.json inspection/001/pass-02.json
data-recovery-cli grade --policy policy.json inspection/001/result.json
```

`compare` 检查来源身份、容量、范围、块大小和模式，逐份给出相对首份的吞吐率、错误块和慢块变化。独立 `grade` 用指定策略重新评估，不覆盖原报告。多轮报告保留前轮触发的复检或拒收结论。需要逐轮重新判读时，向 `grade` 传入各轮文件。

内置 `surface-grade/v1` 是可修改的业务初筛规则，阈值没有经过这批实盘的标定。零值或缺省使用默认值。策略 JSON 示例可保存为 `policy.json`。

```json
{"reviewSlow":1,"rejectSlow":16,"failErrors":3,"reviewWear":90,"reviewTemp":55}
```

| 等级 | 默认依据 |
|---|---|
| F | 可识别的整盘读错达到 3 块 |
| D | 关键 SMART 风险、任何读错、精细复测读错或 ≥1 秒慢块达到 16 个 |
| UNKNOWN | 镜像、分区或无法核验整盘身份。无明确拒收项但覆盖不完整、缺序列号或关键 SMART 数据时也保留判定 |
| C | ≥1 秒慢块达到 1 个、接口 CRC 增加、温度达到 55°C 或 NVMe 已用寿命指标达到 90% |
| B | 符合规则，有 ≥250 ms 的读块，未达到复检阈值 |
| A | 符合规则，未见 ≥250 ms 的读块 |

A / B 需要可核验且前后一致的序列号，全零、UNKNOWN 等占位值无效。还要求全范围读通，并有 ATA 5、197、198 属性或 NVMe 关键警告、已用寿命和介质错误字段。设备驱动不一定能提供全部属性。缺失值不能当作 0。等级不预测未来寿命。

### 用标注样本检查策略

在报告父目录保存 UTF-8 的 `labels.csv`。每行使用独立人工判定的预期等级与对应的首轮原生结果。路径相对于 CSV 所在目录，不接受上级目录、符号链接和重复路径。

```csv
result,expected
batch-01/001/result.json,A
batch-01/002/pass-01.json,C
```

运行 `data-recovery-cli grade-calibrate --candidate policy.json labels.csv`。最多 4096 项、8 份候选规则，默认规则自动加入。`matrix` 以人工等级为行、计算结果为列。`falsePass` 表示人工为 C、D、F 或 UNKNOWN 却计算成 A 或 B 的数量。检查 `unknown`、`disagreements` 及 `distinctDevices`，同盘反复检测不能当成多块独立设备。此命令不访问原盘、不改写结果或应用候选规则。建议另留一组实盘验证选定阈值。

## 专业软件的原始证据

`surface-import` 支持保存 PNG、JPEG 原图，可用 `--attach 2=1` 将第二个输入的截图关联到第一份日志。独立保存返回的 `indexSHA256`，交付前用 `surface-verify --sha256 HEX BATCH_DIR` 校验。参阅[导入说明](DISK-IMPORT.md)和 [Windows 窗口采集](DISK-CAPTURE.md)。截图不参与定级，也不能替代原生测量数据。

## 核验原生报告

```sh
data-recovery-cli surface-audit BATCH_DIR
data-recovery-cli surface-audit --sha256 PREVIOUS_DIGEST BATCH_DIR
```

首次复核日志和报告的内部一致性，另行保管 `digest`。重复复核时传入已保存的摘要。MCP 可调用 `surface_audit`，参数为 `batch` 和可选的 `sha256`，返回文件数量及摘要。桌面端在“扫盘与定级”中展开“核验原生扫盘报告和逐块日志”。详见[核验范围和限制](NATIVE-AUDIT.md)。

## 记录与返回值

| 位置 | 用途 |
|---|---|
| `plan.json` | 原批次计划，含来源、参数、镜像身份，配合任务中的 SHA-256 核验 |
| `task.json`、`index.json` | 批次进程状态、输入数、逐盘结果、等级数量、错误 |
| `summary.html`、`summary.pdf` | 整批报告，PDF 需启用导出 |
| `001/progress.json` | 约每两秒及结束时保存，记录最近已提交进度 |
| `001/result.json` | 最后一轮结果、延迟分布、分段速度、响应图、SMART、复测、历史摘要和等级 |
| `001/blocks.jsonl`、`001/anomalies.jsonl` | 每次主读的偏移、请求和实读字节、延迟、错误。异常日志仅记录错误及 ≥1 秒慢块 |
| `001/pass-01.json` 等 | 多轮时保存每轮结果。第 2 轮起逐块和异常日志也带 `pass-02-` 等前缀 |
| `001/report.html`、`001/report.pdf` | 每盘报告，PDF 需启用导出 |

续扫后的日志仅含本次新增读取，之前的数据保留在原目录。每 1 TiB 按 1 MiB 读块约生成 105 万行记录，需预留足够的输出空间。离线重建不复制逐块日志。原始文件和报告可能含路径、序列号及硬件信息，分享前请核查。

前台扫盘退出码 0 表示任务完成，限量读取也可能返回 0。读错、风险、导出失败或部分来源失败返回 1，参数或预检失败返回 2，中断返回 130。离线导出成功只代表文件已生成。结合批次 `status`、`requested`、`items`、每项 `error`、`fullRead`、`smartAvailable`、`smartRisk` 和 `grade` 汇报。只有 `fullRead=true` 才能说所选来源全范围读通。

## MCP 服务

使用本地 stdio。先创建报告根目录，再按实际授权范围配置程序与参数。每个 `--source` 只允许一个明确来源，不传来源时仅操作已有报告和任务。下面是两份示例镜像的客户端配置。

```json
{
  "mcpServers": {
    "disk-surface": {
      "command": "/absolute/path/data-recovery-cli",
      "args": ["mcp", "--root", "/reports", "--source", "/images/a.img", "--source", "/images/b.img"]
    }
  }
}
```

| 工具 | 入参示例 |
|---|---|
| `sources`、`task_list` | `{}` |
| `smart` | `{"sources":[1]}`，仅用于设备 |
| `surface_start` | `{"batch":"batch-01","sources":[1,2],"jobs":2,"pdf":true}` |
| `task_status`、`task_pause`、`task_resume`、`task_cancel` | `{"batch":"batch-01"}` |
| `grade`、`compare` | `{"results":["batch-01/001/result.json","batch-02/001/result.json"]}` |
| `surface_start` 整批续扫 | `{"batch":"batch-02","sources":[1,2],"resumeBatch":"batch-01","pdf":true}` |
| `grade_calibrate` | `{"labels":"labels.csv","candidates":["policy.json"]}` |
| `surface_import` | `{"batch":"history","files":["raw/hd.txt","raw/victoria.json"],"results":["batch-01/001/result.json"],"pdf":true}` |
| `surface_report` | `{"batch":"reprint-01","results":["batch-01/001/result.json"],"pdf":true}` |

`surface_start` 可传 `mode`、`passes` 和 `jobs`，续扫传 `resume` 相对路径并显式指定一个来源。整批续扫用 `resumeBatch`，必须再次提交全部授权来源编号，不能与 `resume`、`mode`、`passes` 混用。`grade` 和 `compare` 可传 `policy` 相对路径。设备检测另需 `serials` 字符串数组且要求 SMART。MCP 使用编号白名单、独立的报告根目录和相对路径。控制批次时必须重新授权全部来源。还可用 [存储助手](../storage/WISH.md) 规划需求、筛选授权的报告及汇总库存。客户端无法执行任意 shell、恢复写入、云上传或提权。

### 已完成的镜像离线后重启 MCP

若只有第一份镜像已完成且已移走，可按原顺序配置 `mcp --root /reports --offline-source /images/a.img --source /images/b.img`。`sources` 会返回第一项 `offline: true`。随后调用 `surface_start`，传入新批次名、`sources: [1,2]` 和原 `resumeBatch`。离线项仅能沿用已完成记录，不能用于新测、未完成项、实体盘或重新出现的文件。

MCP 在后台任务启动时将授权的报告目录、镜像身份和来源传给子进程。每轮打开镜像时会重新核对文件身份、大小和修改时间。请为 MCP 使用专用报告目录，避免加入无关的个人文件。按需保存完整原始日志，重出报告只复制结果和汇总。

## SMART 数据来源

Windows 和 Linux 的 NVMe 检测使用原生健康日志查询。Windows 还支持协议命令回退。可选的 smartctl 路径优先解析 JSON，老版本可回退到文本。不同驱动、硬盘盒和操作系统提供的序列号与健康指标可能不同，缺失值保留为未知。实现参考 [Windows NVMe 接口](https://learn.microsoft.com/en-us/windows/win32/fileio/working-with-nvme-devices)、[Linux NVMe 头文件](https://github.com/torvalds/linux/blob/master/include/uapi/linux/nvme_ioctl.h) 和 [smartmontools 输出](https://github.com/smartmontools/smartmontools/blob/master/smartmontools/nvmeprint.cpp)。

## 本地验收

`make test-surface` 会编译 CLI、运行诊断测试，并通过真实 stdio MCP 处理临时合成镜像。虚拟 4 TiB + 17 字节用例验证偏移、断点、短读和统计。它不会实际读取数 TiB 的数据。

```sh
python3 scripts/verify-surface.py build/bin/data-recovery-cli --pdf
python3 scripts/verify-surface.py build/bin/data-recovery-cli --seconds 300
```

第二条反复运行独立批次。命令只在临时目录创建合成数据，不枚举或操作物理设备。真实硬件验收仍应覆盖已授权的 SATA、NVMe 和 USB 桥接设备，记录驱动、SMART 完整度、耗时、温度及人工判定。

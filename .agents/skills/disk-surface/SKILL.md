---
name: disk-surface
description: 使用本地 data-recovery-cli 或 disk-surface MCP 对指定硬盘、SSD、分区或镜像做只读检测。适用于批量验盘、SMART 检查、异常区域复测、定级、后台任务、续扫、出具单盘与汇总 HTML/PDF 报告，整批中断恢复、HD Tune 和 Victoria 历史记录导入、按人工标注复核定级规则，以及离线重建报告。搜索丢失文件时用 scan / recover。
---

# 硬盘只读检测与定级

用户明确指定来源后，可自行完成启动、跟踪、保存、定级、出报告和核验。优先使用已配置的 MCP 或本地终端，二选一，避免重复任务。仓库根执行 `make cli` 可构建到 `build/bin/`，Windows 也可以直接使用工具包里的 exe。以 `data-recovery-cli capabilities` 识别版本和功能。

## 识别任务

- 重出报告时优先使用原生 `result.json`。已有 HD Tune 或 Victoria 导出记录时按下方离线流程处理。只有 PDF 或截图时，说明缺少可校验的逐块测量数据。可单独归档原始 PNG、JPEG。不要为了补数据擅自重扫。
- 用户提供镜像时只读取这些文件，不枚举实体盘。镜像报告只说明文件的可读性。
- 实体盘先用 `drives` 和 `smart DEVICE`，按用户给出的型号、容量、序列号核对来源。不能默认扫描枚举到的全部盘。身份不确定、SMART 获取失败或有关键风险、异响、掉盘、数据待抢救时停止，明确告诉用户原因。不要自动提权、关闭同盘保护、写测试数据、修复或格式化。
- 使用与所有源盘分离的输出位置。批次使用尚不存在的新目录，确认剩余空间能容纳每轮逐块记录。不要删除或覆盖历史记录。不要在多个任务中重复使用同一盘。
- 默认一轮完整只读检测。用户明确要求异常复测时用 `--mode deep`，明确要求多轮时用 `--passes N`。`quick` 最多读开头 1 GiB。`random` 对完整块做伪随机排列，不用于推断顺序性能。

## CLI 工作流

选项放在来源前。把以下占位符替换成实际路径和序列号，实盘与镜像分开成批。优先使用后台方式，启动后记录返回的目录和 ID。查询已有任务无需重新启动。

```sh
data-recovery-cli task-list REPORT_PARENT
data-recovery-cli task-start --output NEW_BATCH --pdf IMAGE_A IMAGE_B
data-recovery-cli task-start --output NEW_BATCH --pdf --require-smart --serial SN_A --serial SN_B DEVICE_A DEVICE_B
data-recovery-cli task-status BATCH
data-recovery-cli task-wait --id TASK_ID --timeout 12h BATCH
```

优先用 `task-wait` 等待 `task-start` 返回的 ID，超时或取消等待不会停止扫描。等外层批次状态进入终态，单盘完成后可能仍在生成汇总。轮询至 `complete`、`failed` 或 `cancelled`。每隔几秒观察进度，长任务可降低频率。`paused` 等待恢复，`stale` 代表心跳过期，需要核实进程。控制请求的 `accepted` 只表示收到指令。按需使用 `task-pause`、`task-resume` 或 `task-cancel`，都接批次目录。前台方式使用 `surface`，可按 Ctrl+C 后等待记录落盘。

确认原进程已结束，用户要求继续且旧目录有 `plan.json` 时，优先整批续扫。按原顺序提供全部来源和实盘序列号，使用新目录。旧版仅有 `progress.json` 时逐盘续扫。读错或风险项先交人工核查。原目录、隐藏锁文件和日志要保留。逐盘重新核对来源，沿用断点参数。检测续扫与文件恢复的 `scan-resume` 用途不同。

```sh
data-recovery-cli task-start --output NEW_BATCH --resume-batch BATCH --pdf IMAGE_A IMAGE_B
data-recovery-cli task-start --output NEW_BATCH --resume-from BATCH/001/progress.json --pdf SOURCE
data-recovery-cli grade BATCH/001/result.json BATCH/002/result.json
data-recovery-cli compare BATCH/001/pass-01.json BATCH/001/pass-02.json
data-recovery-cli surface-report --output NEW_REPORTS --pdf BATCH/001/result.json BATCH/002/result.json
```

PDF 依赖本机 Chrome、Chromium 或 Edge。导出失败时保留 JSON 和 HTML，在具备浏览器的普通用户环境执行离线重建。禁止因此重复扫描。离线重建保留检测时的来源路径，不复制逐块、异常或进度文件，须保留原始批次。

## 在 Windows 采集真实窗口

1. 用 `surface-capture --help` 核对当前参数。操作者在专业软件中选盘并启动检测。需仅启动受信任的软件时，独立使用 `--launch EXE --exe-sha256 HEX` 先预览，获得授权后才执行。
2. 采集示例为 `surface-capture --tool HDTune --pid PID --count 3 --interval 30 --output NEW_FRAMES --import-output NEW_REPORT --log LOG --pdf`。要等待尚未导出的文件，追加 `--wait-log-seconds 600`。没有确认关联时省略日志。向操作者展示计划，核对 PID、程序、窗口、设备、输出及日志。不得擅自批准。
3. 操作者批准后原样追加 `--approve DIGEST`。只在成功返回 `captured` 后保存整份 JSON 和独立回执摘要，执行 `surface-verify --capture FRAMES --receipt-sha256 RECEIPT_SHA REPORT`。核实 `captureVerified`、`intact` 和 `pinned`。任务中断必须保留已有证据，不以不完整批次出具检测完成结论。

## 历史记录与定级复核

- 有 HD Tune 或 Victoria 的文本、日志、CSV、JSON 时，用 `data-recovery-cli surface-import --output NEW_DIR --pdf HD_FILE VICT_FILE`。可在输入前加 `--native RESULT_JSON` 对照本项目记录。核对导入条数、原件哈希、来源标识和冲突警告。交付外部记录的汇总，不给第三方报告补写原生等级。支持的字段见工具包内的 [导入说明](../../../docs/diagnostics/DISK-IMPORT.md)。
- 专业软件截图只接受真实原件。Windows 可由操作者[采集指定窗口](../../../docs/diagnostics/DISK-CAPTURE.md)。可按需定时连续采集并在结束后自动归档。不要擅自启动专业软件的扫描，操作者须确认窗口和设备。已明确对应关系时，可用 `surface-import --output NEW_DIR --pdf --attach 2=1 LOG_FILE SCREENSHOT_PNG`。独立保存 `indexSHA256`，用 `surface-verify --sha256 HEX NEW_DIR` 核查，不能把哈希一致表述为软件认证。
- 有人工标注时可用 `data-recovery-cli grade-calibrate --candidate POLICY_JSON LABELS_CSV`。表头为 `result,expected`，首列是相对 CSV 目录的首轮原生 JSON 路径。逐项汇报独立设备数、误放行、UNKNOWN 和分歧原因，不按测试结果自动替换线上策略。

## MCP 工作流

使用 `sources` 列出预先授权的来源。对所选实盘用 `smart` 核对序列号。`surface_start` 接收新批次名、来源编号数组和可选参数，实体盘必须逐盘给 `serials`。示例为两份镜像。

```json
{"batch":"inspection-01","sources":[1,2],"mode":"full","jobs":1,"pdf":true}
```

可用 `task_wait` 传 `{"batch":"inspection-01","taskId":"启动返回的实际 ID","seconds":5}`，未完成时继续等待。通过 `task_status` 查询 `{"batch":"inspection-01"}`。用 `grade`、`compare` 和 `surface_report` 读取根目录内的相对结果路径。检查 `isError` 和 `structuredContent.data`。通过 `task_list` 找回历史批次。整批续扫用 `surface_start` 传 `{"batch":"inspection-02","sources":[1,2],"resumeBatch":"inspection-01","pdf":true}`，省略模式和轮数。导入用 `surface_import` 传 `{"batch":"history","files":["hd.txt","victoria.json"]}`。复核规则用 `grade_calibrate` 传 `{"labels":"labels.csv","candidates":["policy.json"]}`。MCP 重启前已经移走、原批次已完成的镜像可由操作者按原顺序用 `--offline-source` 声明，`sources` 中的 `offline: true` 只能沿用记录。不得将未授权的盘加入 MCP 配置。

## 专业窗口和日志

Windows 的 `surface-capture` 在操作者核对 PID、工具、文件和范围后使用。需要最后一张结果截图时配合 `--log NEW_LOG --wait-log-seconds 3600 --final-frame`。通过 `surface-log-check` 复核日志。覆盖状态 `unknown`、`incomplete`、`conflict` 均不能认定扫描完整，`reported-end` 只代表工具报告到了终点。

仅在用户明确要求启动 HD Tune Pro 只读检测时，按[受控检测说明](../../../docs/diagnostics/DISK-CAPTURE.md)预览实验性 `surface-hdtune`。须分别提供经确认的厂商设备序号、物理盘号、序列号、可信程序摘要和独立输出位置。不要推算盘号或自动批准。软件、序列号、SMART、窗口或导出不符就停止，禁止更换设备重试。保留 Info 原件、扫描日志、截图、导入回执和标准输出，核对摘要。Victoria 仍由操作者启动检测，不按坐标操作窗口。

## 原生证据核验

完整批次结束后，用 `data-recovery-cli surface-audit BATCH` 或 MCP `surface_audit` 传 `{"batch":"inspection-01"}`，检查 `intact` 与全部警告，首次另行留存 `digest`。如果已有独立摘要，传 CLI `--sha256 HEX` 或 MCP `sha256` 字段，并要求 `pinned=true`。可用 CLI 获得逐文件 SHA-256 清单。不要混淆原生批次与第三方导入批次的核验命令，也不要以证据完整代替验收结论。详见[原生证据说明](../../../docs/diagnostics/NATIVE-AUDIT.md)。

## 交付前核验

1. 核对退出码、批次 `status`、`requested` 与 `items` 数量，逐盘检查 `error`。单盘失败后要汇报其他已完成项。续扫时区分 `reused` 沿用、`resumed` 续扫、`pending` 新测与 `blocked` 未重试。读取 `index.json`、每盘 `result.json` 和原批次的 `anomalies.jsonl`。需要精确位置时按需读取 `blocks.jsonl`，避免整份载入大文件。
2. 核对 `fullRead`、`readBytes`、`sizeBytes`、`errorBlocks`、≥1 秒慢块、SMART 可用性与风险。`complete` 仅描述任务状态，`partial` 只覆盖指定范围。全范围读通须有 `fullRead=true`。SMART 缺失写“未获取”。
3. 逐盘列编号、序列号、覆盖率、读错、慢块、等级、判定依据和报告路径，汇总 A/B、C、D/F 与 UNKNOWN 数量。说明使用默认还是指定规则。UNKNOWN 不判合格。区分读错误块与物理坏扇区，不预测寿命或写入性能。
4. 检查每盘报告与 `summary.html`，要求 PDF 时也核对每盘 `report.pdf` 和 `summary.pdf`。报告及数据含路径、硬件序列号，未经授权不要外发。

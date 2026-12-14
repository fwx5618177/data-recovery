# 文件扫描、恢复与镜像 CLI

本文命令仅对传入的单个来源执行操作。批量硬盘读测、定级、进度、PDF 与 MCP 见 [只读扫盘说明](../diagnostics/DISK-SURFACE.md)。MCP 还可规划需求、筛选明确授权的扫描报告及返回授权目录的汇总数据。按文件线索查找、核对候选并恢复见[存储助手](../storage/WISH.md)。恢复写入与克隆不对 MCP 开放。

在仓库根目录用 `make cli` 构建。以下示例假设 `data-recovery-cli` 位于 PATH，并使用镜像文件。请把路径换成已确认的来源和独立输出位置，先创建父目录。处理实体盘时，报告、断点、镜像及恢复文件均应放在其他物理盘上。不要替换来源、拔插硬盘或切换输出挂载点。

## 查找与恢复

```sh
data-recovery-cli scan ./a.img --mode full --checkpoint ./state-01 --output ./scan-01.json
data-recovery-cli recover ./scan-01.json --filter "*.jpg,*.zip" --output ./files-01
```

- `scan` 默认使用 `full`，搜索文件系统元数据并按文件签名扫描。`quick` 检查 NTFS、exFAT、FAT、ext、APFS、HFS+ 和 Btrfs 的文件系统元数据，跳过逐字节签名扫描。快速模式的 `totalScanned` 统计探测目录和验证文件时的读取量，可能包含重复读取。目录损坏、已格式化或快速查找无结果时，请选 `full` 或仅执行签名扫描的 `deep`。添加 `--forensic` 可在支持的文件系统中搜索已删除分区。报告默认名为 `scan-report.json`，已有同名文件时停止。
- `recover` 仅使用可信的本版本报告。打开来源时核对采样指纹，按需重建索引。采样不能证明整盘内容完全相同。
- `--filter` 用逗号分隔文件名通配符，匹配区分大小写。请用引号防止终端先展开。省略该选项会恢复全部文件。空表达式、无效通配符、拼错、重复或漏值的参数会被拒绝。
- `--by-exif-date` 按图片 EXIF 日期归档。请保留默认同盘保护。`--allow-same-disk` 会跳过保护，自动化调用不要添加。`--allow-same-disk=false` 与 `--allow-same-disk false` 均保持保护开启。
- 成功写入的每文件记录见 JSON 返回值中的 `manifest` 路径。复用同一目录会保留旧清单，后续文件依次命名为 `manifest-2.json`、`manifest-3.json`。恢复文件也不会覆盖同名文件。

只需要一次执行时可使用组合命令。组合命令复用当前扫描结果，不另存可供独立恢复的扫描报告。

```sh
data-recovery-cli scan-and-recover ./a.img --mode deep --filter "*.jpg" --output ./files-02
```

## 中断和继续

使用 `scan --checkpoint NEW_DIR` 才会保存断点。请指定父目录已存在的新目录，路径不得包含 `..` 跳转。正常中断请按 Ctrl+C，等程序写完断点并退出。扫描期间在进度回调中约每 5 秒更新，正常结束或取消时再更新一次。

```sh
data-recovery-cli scan-resume ./state-01 --checkpoint ./state-02 --output ./scan-02.json
```

仅为中断任务执行续扫。完成的会话直接使用已有扫描报告。续扫会再次核对来源，保留旧断点，沿用扫描模式与分区搜索设置。需要再次续扫时指定新的 `--checkpoint` 目录。文件系统元数据会重新枚举，签名扫描从已提交的连续读取边界继续。读取失败或日志不完整的区间可能重新读取。不要同时运行同一份来源的扫描和续扫。

## 只读检查和文件预览

```sh
data-recovery-cli files report --report ./scan-01.json --offset 0 --limit 50
data-recovery-cli files session --checkpoint ./state-01
data-recovery-cli files preview --report ./scan-01.json --source ./a.img --id "$FILE_ID" --max-bytes 4096
data-recovery-cli files preview --checkpoint ./state-01 --source ./a.img --id "$FILE_ID"
```

`report`、`session`、`recovery-report` 默认返回前 100 条，`--offset` 从 0 计数，`--limit` 范围 1 至 1000。按 `files`、`total` 和 `hasMore` 翻页。分页限制的是返回条数，仍会读取并核对整份输入。

- `scan`、`scan-resume` 和 `scan-and-recover` 返回 `diagnostics`。保存的扫描报告也包含该字段。`badSectorCount` 是读取器记录的故障区间数，相邻同类故障可能合并。`badSectors` 最多列前 1024 个区间，`truncated` 表示还有未列出的区间。`encryptedCache` 仅在加密读取器提供统计时包含缓存容量、命中、未命中和淘汰等计数。旧报告可能返回 `diagnostics=null`，不能据此判定磁盘健康。还应检查 `gaps`、`skippedBytes`、`zeroFilledBytes` 和专门的扫盘结果。
- `session` 只检查指定的本地断点目录，返回 `savedAt`、`progress`、`completed`、`carverResumeOffset` 等字段。`resumable` 表示未完成且记录了指纹，实际续扫仍要校验来源。检查期间会话变化时请稍后重试。元数据上限 64 MiB，独立基线和日志各 256 MiB。
- 将 `FILE_ID` 替换为选中记录的 `id`。每次只预览一个 ID，必须提供匹配的本地来源和一份可信报告或断点。重新核对采样指纹和必要的文件系统映射后，返回文件开头的 `base64`、实际字节数 `bytes`、`prefixSHA256` 和 `truncated`，默认 64 KiB，最多 8 MiB。预览无需落盘。输出可能包含文件原文，避免将其写入共享日志或发给外部 AI。

## 导出时间线、DFXML 和恢复清单

```sh
data-recovery-cli files timeline --report ./scan-01.json --format json --output ./timeline.ndjson
data-recovery-cli files timeline --report ./scan-01.json --format mactime --output ./timeline.txt
data-recovery-cli files dfxml --report ./scan-01.json --output ./scan.dfxml
data-recovery-cli files recovery-report --manifest ./files-01/manifest.json --limit 10
data-recovery-cli files recovery-report --manifest ./files-01/manifest.json --report ./scan-01.json --output ./recovery.csv
```

所有导出均需现有父目录和新文件名，成功后返回 `sha256`。时间线默认每行一个 JSON 对象。没有原始时间戳时，`found` 事件使用导出时刻，数量见 `foundAtExportTime`，不能用来推断创建或删除时间。`mactime` 采用桌面版的竖线分隔格式，路径含竖线或换行时请改用 JSON。DFXML 使用报告已记录的元数据。

恢复清单须为本工具输出的 v1.0 格式，最大 128 MiB。查看时核对逐项状态及汇总。导出 CSV 时还会核对原报告中的 ID、文件属性和来源，导出所有记录。可能触发表格公式的单元格统一加前导引号。清单中的路径仅供显示，核验实际恢复文件另见 [取证说明](RECOVERY-EVIDENCE.md)。

## 只重试未成功的文件

保存先前 `recover` 标准输出中的 `retryReceipt`，将其作为 `RECEIPT`，并将 `--manifest` 指向实际返回的清单。先执行第一条命令。核对 `status=preview`、`ids`、`selected`、`output` 后，再将这次预览的 `approval` 作为 `APPROVAL` 传给第二条命令。

```sh
data-recovery-cli files retry --source ./a.img --report ./scan-01.json --manifest ./files-01/manifest.json --receipt "$RECEIPT" --output ./retry-01
data-recovery-cli files retry --source ./a.img --report ./scan-01.json --manifest ./files-01/manifest.json --receipt "$RECEIPT" --output ./retry-01 --approve "$APPROVAL"
```

默认仅选择失败和部分恢复的文件。需要纳入被跳过的记录时，两次命令均添加 `--include-skipped`，包括此前因重复或校验问题跳过的项目。成功项不会重试。新目录必须不存在，不能绕过同盘保护。执行前重新核对原始来源指纹，写入发生中断时保留已生成文件。下一次重试须使用新返回的清单和回执。

回执把报告、清单、来源指纹和路径绑定在一起，审批还绑定候选 ID、跳过项设置和新目录。摘要和回执不能认证发布者身份，请单独保管可信的原始输出。没有独立报告或可信回执的旧任务、`scan-and-recover` 结果无法直接用此入口重试。

## 创建只读来源的镜像

```sh
data-recovery-cli clone ./a.img --output ./copy.img --chunk-kib 4096 --max-bad-percent 10
```

`clone` 创建新文件，拒绝覆盖。默认每次读取 4 MiB，失败后按 4 KiB 小块重试。无法读取的部分填零，累计超过指定百分比则停止。百分比范围为大于 0 至 100。核对 `progress.bytesTotal`、`bytesWritten`、`progress.bytesOK`、`progress.bytesBad` 以及退出码。填零、取消和失败均须单独标记。镜像可能预分配到源盘大小，切勿仅凭文件大小认定完成。

## BitLocker 与 NTFS 日志

```sh
data-recovery-cli bitlocker-detect ./a.img
data-recovery-cli bitlocker-detect ./a.img --deep
data-recovery-cli usn-list ./ntfs-partition.img --max-bytes 67108864
```

- BitLocker 默认只检查卷头和 GPT、MBR 分区起点。`--deep` 扫描每个按 512 字节对齐的卷头候选。检测结果在 `volumes` 数组中。读错会返回失败，之前已识别的卷仍可查看。
- `usn-list` 接受以 NTFS 引导扇区开头的卷或镜像。支持混合版本的 USN V2、V3、V4 记录。默认最多解析 64 MiB，上限 256 MiB。`scannedBytes` 为本次读取的实际日志数据量，不计 MFT 遍历和稀疏区。若 `journalFound=false`，本次未找到日志，不能由此推断没有删除记录。`limitReached=true` 时已达到本次读取上限。

V2 和 [V3 文件名记录](https://learn.microsoft.com/en-us/windows/win32/api/winioctl/ns-winioctl-usn_record_v3)可提供删除事件。V3 的文件与父目录标识以 128 位原始字节的十六进制字符串保存在 `FileID128` 与 `ParentID128` 中，无法映射到 MFT 编号时用 -1。[V4 记录](https://learn.microsoft.com/en-us/windows/win32/api/winioctl/ns-winioctl-usn_record_v4)提供[变更区间](https://learn.microsoft.com/en-us/windows/win32/api/winioctl/ns-winioctl-usn_record_extent)，缺少文件名和时间，故仅参与统计。读取到日志时，`records` 给出各版本条数及区间总数。遇到未知版本、损坏或截断时保留已解析结果，返回 `partial`，并分别查看 `records.unsupported` 和 `records.invalid`。

## 自动化结果

`files` 系列使用 `schema=data-recovery.files/v1` 与 `action`。完成或仅返回审批预览时退出码为 0，已执行但未完整恢复时退出码为 1。参数或输入校验失败等情况下会返回 `status=failed`，退出码为 2。

其余单来源命令将进度写到标准错误，标准输出只产生一个 JSON 对象。结果使用 `schema=data-recovery.file/v1`，包括 `command`、`status`、`exitCode` 和按需提供的 `error`。参数错误不会启动任务。旧脚本读取 BitLocker 数组时需要改为访问 `volumes`。

| 退出码 | status | AI 或脚本应执行的核对 |
|---|---|---|
| 0 | complete | 检查命令对应的输出、计数与清单。扫描成功可以找到 0 个文件 |
| 1 | partial 或 failed | 查看 error 和已有输出，检查读错、填零、跳过和清单写入情况 |
| 2 | invalid | 修正参数，不要删除过滤条件后重试 |
| 3 | no_match | 本次选择 0 个文件，未执行恢复 |
| 130 | cancelled | 等待退出后再检查断点或部分输出 |

恢复命令返回 `filesFound`、`selected`、`summary` 和 `manifest`。执行前无匹配时没有清单。失败时保留可提供的诊断字段。扫描和恢复报告可能含路径、文件名与设备信息，请仅与获准人员共享。

恢复文件取证命令请参考 [取证说明](RECOVERY-EVIDENCE.md)。

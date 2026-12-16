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

## 历史故障分组

```sh
data-recovery-cli smart <device> --historical
```

此选项保留 smart 的退出码。输出的 `smart` 为原有结果，`historicalAvailable` 为真时另含 `historical`。只有明确读到 ATA 5 和 197 两项原始计数才分组，缺失不会按零处理。明确的 NVMe 状态不套用此表。分组依据为两项原始计数是否大于零。此功能使用 [Backblaze Drive Stats](https://www.backblaze.com/cloud-storage/resources/hard-drive-test-data) 2013 年与 2016 年第一季度的历史样本，不能外推到当前具体设备。可用性和设备健康分别判断，不改变现有定级。

`observedCohort` 中的 n 和 failures 是已观察到失效或有第 30 天记录的数量与失效数。censored 是未观察到事件且缺少期末记录的数量。wilson95 对完整随访比例给出区间。kaplanMeier 把未失效且退出观察的设备记为右删失，按最后一次观察日期退出风险集。riskSet 为该日开始时的在险数。failureProbability 为自基准日起至对应日期的历史累积故障率。不能据此推算还可用几天。

原有字段保留 2013 年观测结果。可选的 `historical.laterWindow` 包含 2016 年的时间起点和同组观测结果。各窗口少于 100 个完整结局时不展示该组。不要合并窗口计算设备数量或据此预测个盘寿命。

下载官方年度及季度 ZIP 后可离线重建。需要 Python 3.11 或更高版本。

```sh
python3 scripts/calibrate-drive-risk.py data_2013.zip
python3 scripts/calibrate-drive-risk.py data_2013.zip --test-archive data_Q1_2016.zip --test 2016-02-29
```

脚本按序列号摘要奇偶划分互不重叠的设备。用 6 月 1 日基准数据估算四组发生率，按全体发生率加入权重为 100 的平滑项。用 11 月 30 日起 30 天做留出验证。内置输出显示留出组实际观测，未将训练概率用于个盘预测。变更日期时要求同一归档内有两个不重叠的完整观察窗口。各型号 SMART 含义可能有差异，退出观察也可能与故障有关。

## 图片验证与修复

桌面端在文件列表中选择预览。已导出的照片可以在“其他工具”中的“图片验证与修复”单独处理。请先保留原始导出，在另一块物理盘上选择副本目录。若只有原盘且数据重要，先做只读镜像，再对镜像扫描。

```sh
data-recovery-cli files preview --report ./scan-01.json --source ./a.img --id "$FILE_ID" --thumbnail
data-recovery-cli local photo-repair --image ./export/PIC.JPG --output ./copies-01
# 核对预览计划、sourceSha256 和新目录，把 approval 值赋给 APPROVAL 后执行
data-recovery-cli local photo-repair --image ./export/PIC.JPG --output ./copies-01 --approve "$APPROVAL"
```

- `--thumbnail` 与 `--max-bytes` 互斥。返回 JPEG 缩略图的 Base64，最长边 1280 像素。`embedded=true` 表示只看到了内嵌缩略图，`method` 表示用了修复候选。仅首帧可见的多帧文件仍需复核。预览失败不代表原始字节无法导出。
- `local photo-repair` 操作已有文件，要求新目录。审核绑定输入摘要，输入变化后需要重新预览。原图能解码时不另存。结果在 `result` 中，仅得到缩略图、损坏或未验证时命令返回 `partial` 和退出码 1。
- `recover` 按文件系统映射导出，原始文件使用 `outputPath` 和 `sha256`。扫描阶段的快速检查仅供筛选。导出时用写入后回读的完整字节解码。修复副本与缩略图单独保存，路径、摘要、长度和方法分别记录在 `image.copyPath`、`image.copySha256`、`image.copyBytes` 和 `image.method`。核验清单时也要核验这些副本。

| `image.status` | 含义 |
| --- | --- |
| `decoded` | 原始导出通过解码。文件内容、拍摄身份和覆盖情况仍需核对 |
| `repaired` | 已另存可解码副本。可能补过表或结束标记、重组碎片，或将缺失区域填灰 |
| `thumbnail` | 仅提取出可解码的 EXIF 缩略图 |
| `unverified` | 格式、帧数或资源上限阻止了完整验证 |
| `damaged` | 文件结构或解码未通过，没有可交付的修复副本 |

自动化应同时检查记录的 `state` 和 `image.status`。除已解码原图外，上述图片记录都按 `partial` 处理。FAT 已删除文件的多簇链若已释放，只在整段为空闲簇时尝试连续提取。即使解码成功，仍标为 `partial`，进程退出码为 1。发生已知簇占用冲突时，不读取冲突文件。exFAT 按[微软规范第 7.6.5 节](https://learn.microsoft.com/en-us/windows/win32/fileio/exfat-specification#765-validdatalength-field)处理有效长度，存在活动分配位图时检查已删文件的占用冲突。空闲标记无法证明数据从未被覆盖。

JPEG、PNG、GIF、BMP、WebP 和 TIFF 使用 Go 标准库或 `golang.org/x/image` 解码。HEIC/HEIF 静态图使用 `gen2brain/h265`，AVIF 静态图使用 `gen2brain/avif`。正式包和 Makefile 使用 `-tags nodynamic` 内置 AVIF 的 WebAssembly 解码器。Windows 手工编译也请添加这个标签，否则 AVIF 只标为未验证。多帧、多页和动画仅解出首帧时不会判定整份文件通过。

v3.2.1 在基线 JPEG 前缀末端中断时，已完成至少四个最小编码单元且满一行或已完成八个单元即可保留局部结果。若错误发生在外来数据内部，则至少要求一整行和八个单元，仅保留至最后完整单元所在字节。编码合法不能证明内容归属。重启间隔内解码中断时只允许按正确序号接续。方法 `partial-decode` 以灰色标明缺失区域，副本经过重新编码。方法 `jpeg-fill` 尝试跳过至多八处连续零或全一字节的插入区，经过压缩块数量、末位与完整解码复核。对插入位置和长度的推断可能有误，输出始终需要人工评估。截断处的零字节可能无法与介质填充区区分。普通用户升级后需要重新扫描只读镜像。

批量导出保持顺序、回读校验和防覆盖。macOS 同卷分批同步，先逐文件执行 fsync，再发出设备缓存刷新，完成后才发布。解码可与同步并行，逐个文件回读的 SHA-256 一致后才能使用预检查结论。

图片基准工具需要 Python 3.11+ 和 Pillow。在有足够临时空间的环境运行 `python3 scripts/verify-photo-corpus.py /path/to/data-recovery-cli /path/to/jpeg-directory`。只对本地文件创建临时测试镜像，不修改原照片。四组为完好、缺尾、截半和两处插入零区。使用互不重复的完整 JPEG，单张不超过 16 MiB、3200 万像素。程序报告候选、原始范围、摘要、像素和错误成功数。用户原始目录不会被上传。

自 v3.1.1 起，深度扫描可发现部分缺少结束标记（EOI）的 JPEG。旧报告未列出这些照片时，请针对只读镜像重新运行 `scan --mode deep`。基线图要求能读出完整的压缩块，渐进式图仅在候选边界试解码。连续填充、文件尾或下一张 JPEG 的起点可触发检查。发现候选不会改写源盘。执行 `recover` 后，核对清单里的原始输出和另存的修复副本，`partial` 会使 CLI 返回 1。能解码仍可能缺少画面细节，不能据此认定与原图逐字节一致。

照片解码输入上限为 64 MiB、单边 16384 像素、总计 6400 万像素。OCR、查重和 JPEG 局部解码使用较小的资源预算。超过解码上限的文件仍可尝试原始导出。JPEG 重启标记和 PNG 块边界支持最多 8 个断点，累计前向搜索间隙不超过 16 MiB。文件系统来源只使用该文件的逻辑字节，仅深度扫描的签名候选可向后搜索。重组通过解码也要核对画面，已覆盖的像素无法从覆盖后的字节还原。

### 可选 RAW 解码

默认只做可用的 RAW 容器检查与 EXIF 缩略图提取。有本地 LibRaw 时，可在启动桌面端或 CLI 前设置环境变量 `DATA_RECOVERY_LIBRAW=1`，同时设置 `DATA_RECOVERY_RAW_TEMP` 为已存在的私有工作目录绝对路径。请将该目录放在另一块物理盘，避免覆盖待恢复数据。使用该功能时，预览和验证会在此写入只供解码的副本，调用结束后删除。中断进程后请检查残留。未指定工作目录时禁止调用外部解码器。

程序只使用系统安装位置。Linux 使用 `/usr/bin/dcraw_emu`，macOS 使用 `/opt/homebrew/bin/dcraw_emu` 或 `/usr/local/bin/dcraw_emu`，Windows 使用 `C:\Program Files\LibRaw\bin\dcraw_emu.exe`。请使用可信且及时更新的 LibRaw。单次限时 30 秒，输出的全尺寸 TIFF 需再次通过独立解码。未支持的相机、超时、解码警告都保留为未验证。

### 复测

```sh
go test -count=1 ./internal/{carver,imagefile,validator,recovery,fat,exfat}
go test -run '^$' -bench '^BenchmarkPhotoRecovery$' -benchtime=1x -benchmem ./internal/recovery
```

基准按删除、目录丢失、缺少 JPEG 结束标记和全覆盖四种固定场景分别报告发现率、输入字节保留率、原图 SHA-256 一致率、原图或副本可解码率、误报成功率、耗时和分配量。每组只代表该固定样本。Linux 集成测试 `scripts/verify-filesystems.py` 另用 mkfs.fat 和 mtools 写入并删除大于 2 MiB 的 PNG，检查预览、恢复状态、原始摘要和镜像未改动。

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

`clone` 创建新文件，拒绝覆盖。默认每次读取 4 MiB，失败后按对齐区间二分，最小读取单位为设备逻辑扇区。无法读取的部分填零，累计超过指定百分比则停止。百分比范围为大于 0 至 100。核对 `progress.bytesTotal`、`bytesWritten`、`progress.bytesOK`、`progress.bytesBad` 以及退出码。填零、取消和失败均须单独标记。输出的 `zeroFilledRanges` 记录补零区间（字节偏移、长度），连续区间合并，超过 4096 段时 `gapsTruncated` 为真。设备掉线或超过坏道预算时停止，机械异常请先停机。镜像可能预分配到源盘大小，切勿仅凭文件大小认定完成。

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


### v3.2.1 验证补充

对于不超过 256 MiB 的小镜像使用 2 MiB 读取块。大盘维持原有读取块大小。相片按最多 32 个原件及 16 MiB 原始输入分批。只缺结束标记的基线 JPEG 可以与原件一起暂存，独立校验并另存副本。取消后仅清理未发布的临时文件。

镜像采集在短读后保留已取得的完整逻辑扇区，从未读尾部继续。中止或输出补零时检查返回的实际进度和缺口列表，不能用预分配文件的长度代表完整度。

使用已备份的独立照片语料执行下列命令。每种条件复用同一批原图。随机插入与原像素被覆盖是不同的故障，局部图不计为完整还原。

```sh
python3 scripts/verify-photo-corpus.py /path/to/data-recovery-cli /path/to/photos --modes clean missing half quarter gaps mixedFill nonuniform
```

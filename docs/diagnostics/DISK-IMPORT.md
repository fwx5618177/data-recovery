# 导入 HD Tune 与 Victoria 历史记录

`surface-import` 只读取指定的本地文本、CSV、JSON 和 PNG / JPEG 原始截图。导入过程不会打开文档内提到的盘符，不会对硬盘发起检测。结果使用独立的 `data-recovery.external/v1` 格式。第三方的进度、错误和速度只用于核对，不能生成原生检测等级。

## 批量导入

桌面端进入 **扫盘与定级**，点 **导入 HD Tune / Victoria**，确认保存位置和是否生成 PDF，再点 **选择文件并导入** 多选原件。为已有单盘报告补图可在 **查看历史报告 → 查看详情** 中选择附截图导出。结果写到新的子目录，导入失败时核对逐项错误。若需要手动关联截图、指定格式或对照原生结果，请用下面的 CLI 命令。

在仓库根目录运行 `make cli`。下文用 `data-recovery-cli` 指代实际命令行工具。选项放在全部输入文件之前。

```sh
data-recovery-cli surface-import --output history-01 --pdf hdtune.txt victoria.log blocks.csv
data-recovery-cli surface-import --output history-02 --format victoria --native batch-01/001/result.json --native batch-01/002/result.json raw/vict_scan_d1.json
```

- `--output` 必须是尚不存在的新目录。单批最多 256 份外部记录，`--native` 可重复指定最多 256 份原生 `result.json`。
- `--format auto` 默认按工具标识或字段特征识别。格式不明确时用 `--format hdtune` 或 `--format victoria`，一次只传同一格式的文件。明确的工具标识与参数冲突时拒绝导入。
- `--pdf` 通过 Chrome、Chromium 或 Edge 另存整批 PDF。失败时先查看 HTML 和 JSON，再从原文件或存档副本导入新目录。无需重新扫盘。
- 仅接受每份不超过 16 MiB 的普通文件。文本和 CSV 每行最多 64 KiB。使用 UTF-8 或带 BOM 的 UTF-16，其他编码建议另存副本并单独保留原件。每份记录对应一个设备和一次检测。
- 支持下列字段约定，无法解析软件专有数据库、任意脚本格式或从 PDF 中拆出的图文结构。`docs/报告.pdf` 附录中的 JSON 文件名只表明原件位置。若缺少原件，不能从截图反推出完整数据。

## 保存专业工具截图

```sh
data-recovery-cli surface-import --output images --pdf --format victoria screen.jpg
data-recovery-cli surface-import --output evidence --pdf --attach 2=1 --attach 3=1 scan.log start.png end.png
```

- 可只提交截图，也可与日志、原生对照一起提交。`--attach 2=1` 表示由操作者声明第二项截图属于第一项报告。输入从 1 编号，文字报告排在对应截图之前。每张截图最多关联一份报告，同一份报告可以关联多张图。未显式关联时各自归档，不会按文件名或时间猜测对应关系。
- `--format` 标注截图来源工具。未指定时显示“未核实”。不论是否指定或关联，截图均标记为用户提供、未经验证，不读取图中数值，不填补 SMART、序列号、测量范围或等级。外部软件的运行、截图和原始导出需要在该软件中完成。
- 支持完整的静态 PNG、JPEG。单边最多 8192 像素，单图最多 16,777,216 像素，单批合计最多 100,663,296 像素。损坏、动画或超限文件会报告导入失败。
- 保留逐字节原件及 SHA-256。预览取原始像素解码后以 PNG 保存，不使用 EXIF 旋转和其他元数据。HTML 依赖各记录子目录中的 `view.png`，点击“按原尺寸查看”可放大检查。PDF 按横竖比例排版并内嵌图片。截图可能包含个人文件名、序列号、账号及通知，请检查后再分享。
- MCP 的 `surface_import` 也可将截图放入 `files`。保留原件和哈希，关联由 CLI 显式指定。

## 可识别的数据

以下样例均为演示数据。字段依据公开的 [HD Tune 文本样例](https://www.technopat.net/sosyal/konu/windows-8-1-mavi-ekran-hatasi.1629519/page-2) 和 [Victoria 日志样例](https://4pda.to/forum/index.php?showtopic=1074793&st=20) 及本项目约定整理。不同版本或本地化输出可能需要按以下字段另存。

### HD Tune 错误扫描文本

```text
HD Tune Pro: EXAMPLE-01 Error Scan
Serial Number: DEMO-A
Scanned data: 4000 GB
Damaged Blocks: 0.0 %
Elapsed Time: 7:10:21
```

损坏块比例必须带百分比单位。未提供的错误数、序列号、扫描时间和进度会留空。即使显示损坏比例为零，也不会据此推算已读取的字节数。

### Victoria 读测日志

```text
11:22:33 : Model: EXAMPLE-01; Capacity: 120000 LBAs; SN: DEMO-A; FW: A1
11:22:35 : Starting Reading, LBA=0..119999
11:22:38 : *** Scan results: Warnings - 0, errors - 0. Last block at 119999
11:22:39 : Speed: Average 115 MB/s
```

`endLBA` 是目标终点，`lastLBA` 是最后报告的位置。两者分开保存。进度不足 100% 或最后位置未达目标时显示核查提示。日志中逐条识别到的读错和慢块仅计入 `loggedErrors` 与 `loggedAtLeast1s`，与软件汇总的 `errors` 和 `warnings` 分列。

### CSV

支持逗号、分号和制表符。可提供一行摘要或多行逐块数据。逐块数据需包含 `LBA` 和 `Time (ms)`、`Status`、`Error` 中至少一列。

```csv
Tool,Model,Serial,Start LBA,End LBA,Last LBA,Progress,Errors,Warnings
Victoria,EXAMPLE-01,DEMO-A,0,119999,119999,100%,0,0
```

```csv
LBA,Time (ms),Status,Serial
0,10,OK,DEMO-A
2048,1230,OK,DEMO-A
4096,,ERR,DEMO-A
```

按行统计，缺少块大小时不估算总读取量。即使数据全部来自异常行，计数也仅代表文件中的记录。

### JSON

每个文件一个对象。可分组到 `device`、`disk`、`scan`、`summary`、`result`、`metrics`。序列号须为字符串。可识别的常用字段如下。

```json
{
  "tool": "HD Tune",
  "device": {"model": "EXAMPLE-01", "serial": "DEMO-A", "firmware": "A1"},
  "scan": {"damagedPercent": 0, "scannedData": "4000 GB", "elapsed": "7:10:21"}
}
```

```json
{
  "tool": "Victoria",
  "model": "EXAMPLE-01",
  "serial": "DEMO-A",
  "capacityLBA": 120000,
  "startLBA": 0,
  "endLBA": 119999,
  "lastLBA": 119995,
  "progressPercent": 100.0,
  "errors": 1,
  "warnings": 3,
  "averageMBps": 115.2
}
```

百分数使用 0–100，LBA 和错误数为非负整数。未知字段保留在原件中，摘要不会编造缺失数据。工具名、序列号、容量或同一指标出现冲突时需要复核。

## 核对与归档

| 生成文件 | 内容 |
|---|---|
| `index.json` | 批次状态、各文件的 SHA-256、已识别的外部字段、原生对照、提示和错误 |
| `summary.html`、`summary.pdf` | 整批核对报告。PDF 需指定导出选项 |
| `001/original.bin` | 第一份可读取输入的逐字节副本。按输入顺序编号，扩展名统一为 bin |
| `001/view.png` | 仅截图生成，供 HTML 和 PDF 使用的原始尺寸预览 |
| `001/external.json` | 单份导入结果。只对外部记录使用，不能供 `surface-report` 或 `grade` 当作原生结果 |

提供 `--native` 后，仅当原生设备前后序列号均与外部记录的非空序列号一致，且已知型号、容量与 LBA 口径没有冲突时，才显示原生对照。对照中的等级仅属于该原生记录。重复序列号、缺失属性或人为改写的原件均会影响可信度。哈希便于核对导入后的副本，不能证明原始测量的真实性。

一份来源解析失败时其余来源继续处理，整批返回非零退出码。检查 `index.json` 每项的 `error` 与 `notes`。`status=complete` 仅表示成功导入。即使存在读错也可能成功导入，请核对原始测量和提示。

## 离线核对完整性

导入成功时把命令返回的 `indexSHA256` 单独保存在可信位置。该值是存档 `index.json` 的 SHA-256，保存在返回值里，避免索引自引用。移动整个目录后仍可校验。

```sh
data-recovery-cli surface-verify evidence
data-recovery-cli surface-verify --sha256 "$SAVED_INDEX_SHA256" evidence
```

MCP 用 `surface_verify`，参数 `batch` 是报告根目录下的导入批次名，`sha256` 可传独立保存的摘要。

校验程序仅打开选定目录下按编号排列的存档文件，不访问原设备或索引里的绝对路径。它会核对原件、每项 JSON、截图预览、汇总 HTML 和已登记的 PDF。文件丢失、链接替换、摘要不匹配时会返回非零退出码。旧版本没有报告摘要的存档可以用原件重新导入新目录。

`intact=true` 说明已登记的文件一致，`pinned=true` 表示同时匹配了本次提供的独立摘要。没有可信的独立摘要时，无法排除原件与索引一起被替换。`importStatus` 仍须单独核对。导入失败的记录也可能留有逐字节原件。摘要校验无法认证截图来自何种软件，也无法证明设备健康或原始结果真实。

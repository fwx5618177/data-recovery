# 按正文复核已选误删候选

同名年报可能对应不同版本。先用 `wish find` 按文件名、类型、删除状态和创建时间筛选，保存候选 JSON。再用 `wish content` 仅读取已选候选的正文，在本机核对已知的部门、项目或标题词。这个步骤不会恢复文件、写出正文、修改候选清单或启动文档软件。

## 使用方法

以下示例假设操作者已经核对来源镜像和 `review.json` 的内容，将原始 `digest` 与两个候选的完整 `id` 分别存入 `DIGEST`、`ID_A`、`ID_B`。命令行参数可能保留在 shell 历史中，请避免输入敏感凭据。

```sh
data-recovery-cli wish content \
  --source /images/source.img --report /reports/scan.json \
  --review /reports/review.json --approve "$DIGEST" \
  --id "$ID_A" --id "$ID_B" --term 经营分析 --term 年度报告
```

- 每次明确指定 1 至 32 个 `--id`。只允许原始 `matches` 或 `alternatives` 中展示的 ID。不能用 USN 线索、通配符、未展示的条目或重复 ID。
- 允许 1 至 8 个 `--term`，每个不超过 64 个字符。按 Unicode NFKC 和小写规范化后逐字匹配。可以同时提供“年报”和“年度报告”。不同关键词的命中数量决定排序，数量相同保留请求顺序。不会由模型扩展搜索范围。
- 复核会重新读取报告、校验审核摘要、核对用户另行指定的原来源与采样指纹，按需重建文件系统索引。条件变化、来源变化或 ID 不符会拒绝操作。采样指纹不能证明整盘每个字节均未变化。
- 输出 `digest` 沿用原审核摘要，`terms` 回显用户输入。`results` 逐项返回 `id`、`status`、`matchedTerms`、`reason` 和适用的 `method`。方法包括纯文本 `text`、Office XML `office`、旧版 Office `legacy`、PDF 文字 `pdf`、含 OCR 的 PDF `pdf-ocr`、图片识别 `ocr`。汇总字段为 `matched`、`unknown`、`unsupported`。不返回文件内容或上下文片段。
- 确认后仍需使用原清单和摘要单独执行 [文件恢复](CLI-RECOVERY.md) 中的恢复流程。`wish content` 不勾选任何条目，也不会将备选提升为确定匹配。

| 状态 | 含义 |
| --- | --- |
| `matched` | 可提取正文中存在所列关键词。仍要核对文件版本、时间与来源 |
| `not_found` | 在支持提取且成功读取的范围内未发现关键词。不能排除图片、公式或其他未读取部分含有目标内容 |
| `unknown` | 读取不完整、编码或结构无法验证、无可提取正文、加密或超出限额 |
| `unsupported` | 扩展名不支持或图片未开启 OCR，不读取该文件的正文 |

## 读取范围

- TXT 和 CSV 支持 UTF-8、带 BOM 的 UTF-16，遇到非 UTF-8 时也接受能够逐字节往返的 GBK 编码。按纯文本检查，不计算公式。
- DOCX 检查主文档段落。PPTX 检查幻灯片文本。XLSX 检查工作表单元格的文本和值，仅计入被单元格引用的共享字符串。段落或单元格内可以跨格式匹配。
- 旧版 DOC 支持 Word 97 起的复合文档主正文，跳过域和域结果。XLS 支持 BIFF8 可见工作表引用的共享字符串和文本单元格。PPT 支持没有历史增量编辑的文档中可核实的幻灯片文本。未支持的结构或版本可能返回 `unknown`。不会扫描未分配的复合文件空间或搜索原始字节串。
- PDF 默认只提取文字。macOS 在受限子进程中使用 PDFKit。其他平台内置的只读解析器支持传统交叉引用表、直接长度的无压缩或 Flate 页面内容流及常见文字绘制指令。加密、增量更新、对象流、特殊字体或字符映射可能导致无法解析或漏识。每份最多 32 页。
- 不运行文档中的宏、脚本或公式，不跟随外部链接，不解压到磁盘。不检查嵌入的 Office 对象、页眉页脚、批注和演讲者备注。
- 单文件正文来源最多 8 MiB，每次累计最多 64 MiB。超过限额的候选按请求顺序标为未知。读取来源指纹、扫描报告和重建索引另有开销。
- Office 压缩包最多 2048 个条目和 128 个正文部件。单个 XML 最多 8 MiB，每个文档的正文 XML 合计最多 16 MiB，每次解析最多 128 MiB。异常嵌套、过长文本单元或损坏的部件会中止该文件的判定。

## 本机 OCR

仅在需要检查扫描件或图片时，给以上命令增加 `--ocr`。候选仍须在原审核清单内且已明确选择。识别可能误读数字、空格或相近字，命中后应人工核对。空白页或部分页面未能识别且没有任何命中时返回 `unknown`。

| 平台 | 开启 OCR 后的行为 |
| --- | --- |
| macOS | 使用系统 Vision 识别 PNG、JPEG。PDFKit 提取不到文字的页面才进行 OCR，每份最多处理 8 个这样的页面。依赖系统自带的 `sandbox-exec` 和 `osascript` |
| Windows | 用系统 Windows PowerShell 运行程序内置的固定脚本，调用 [Windows PDF](https://learn.microsoft.com/uwp/api/windows.data.pdf.pdfdocument) 和 [本机 OCR](https://learn.microsoft.com/uwp/api/windows.media.ocr.ocrengine)。PDF 逐页渲染识别，最多 8 页。核对输入字节数、类型、页码和返回页数。图片超过本机 OCR 边长时按比例缩小。依赖可用的简体中文或英文 OCR 语言包与本机执行策略 |
| Linux | PNG、JPEG 识别依赖 `/usr/bin/bwrap`、`/usr/bin/prlimit`、`/usr/bin/tesseract` 及系统简体中文或英文模型。PDF 扫描页另需 `/usr/bin/pdftoppm`。系统必须允许创建隔离的用户和网络命名空间。缺少组件时仍可提取支持的 PDF 文字，无法识别的图片或扫描页返回 `unknown` |
| 其他系统 | 仍可检查支持的 PDF 文字。缺少可用的本机 OCR 组件时，图片或无文字的扫描页返回 `unknown` |

图片仅接受 PNG、JPEG，单边最多 8192 像素，总计最多 1200 万像素。PDF 和图片单个文件的组件调用限时 10 秒，每次复核共 30 秒，单文件组件返回的文字上限 2 MiB。文件内容只通过内存和进程管道传递，不放进命令参数或临时文件。不自动下载模型、不调用云端 OCR。macOS 子进程限制网络、文件写入和创建子进程。Windows 依赖系统组件与系统权限控制，未另建操作系统级沙箱。缺少组件、超时、超限或被系统策略阻止时，结果可能为 `unknown`。

Linux 使用 [Bubblewrap](https://manpages.debian.org/bookworm/bubblewrap/bwrap.1.en.html) 分别隔离渲染和文字识别，断开外部网络，只读挂载指定程序、运行库和必要的系统字体或模型。每个进程限制 768 MiB 地址空间和 8 秒 CPU 时间。隔离失败时不会直接调用外部工具。开启 OCR 后，[Poppler 渲染器](https://manpages.debian.org/bookworm/poppler-utils/pdftoppm.1.en.html) 将 PDF 页面按最长边 1600 像素送入管道，识别时一次只处理一页灰度图。页面较大且文字稀少时，在同一时限内以半尺寸再识别一次，两次结果各自匹配关键词，避免跨段拼接。检测到第 9 页、页码不连续、页面截断、渲染器报错或识别失败时，整份 PDF 返回 `unknown`。需检索较长文档的文字层时可关闭 OCR 再复核。

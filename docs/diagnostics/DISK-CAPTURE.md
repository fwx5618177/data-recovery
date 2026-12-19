# 采集 HD Tune 或 Victoria 窗口并归档

Windows 10/11 桌面可在 **扫盘与定级 → 连续截图并生成报告** 中操作，也可用 `surface-capture` 或[独立 PowerShell 脚本](../../scripts/capture-disk-window.ps1)。CLI 使用安装在标准 Program Files 目录下的 PowerShell 7.2 及以上版本，运行内嵌脚本。两种入口均要求可交互桌面和本地绝对路径。采集已有窗口时由操作者先选盘并发起测试。HD Tune Pro 部分版本另有实验性命令可以启动只读检测。采集只读取选定主窗口，不操作第三方界面，不获取全屏、不上传文件。

## 在桌面版选择窗口

1. 在 HD Tune 或 Victoria 中选好硬盘，开始检测。让主窗口保持可见，先处理弹出的对话框。
2. 展开 **连续截图并生成报告**。只有一个匹配的窗口时会自动选中，多个窗口时按标题选择。后打开的窗口可以点 **刷新窗口** 查找。桌面版无需输入进程 ID。
3. 默认每 30 秒截图一次，共 3 张。选择保存目录和是否生成 PDF，需要日志时再展开 **附加检测日志**。
4. 点 **预览采集计划**，核对窗口和检测盘，再确认开始。采集时保持窗口可见，不切换设备、不调整大小。检测程序重新启动后请刷新并重新预览。

截图功能需要 Windows 交互桌面和安装在 Program Files 下的 PowerShell 7.2 或更新版本。找不到窗口时，检查检测工具是否最小化、两个程序的权限级别是否一致。已有截图或记录可直接使用 **导入 HD Tune / Victoria**。

## 可选的受控启动

已打开专业软件时跳过此步。首次启动可用以下命令预览。请先把 `$TrustedExeSHA256` 设成从可信渠道确认的专业软件 EXE 文件 SHA-256，并替换示例路径。

```powershell
$launch = @('surface-capture', '--tool', 'HDTune', '--launch', 'C:\Tools\HDTunePro.exe', '--exe-sha256', $TrustedExeSHA256)
& .\data-recovery-cli.exe @launch
```

核对返回的 `plan` 中软件路径、版本、哈希和离线签名状态。决定启动时，把本次预览输出的 64 位十六进制 `approval` 设为 `$LaunchApproval`，单独执行以下命令。

```powershell
& .\data-recovery-cli.exe @launch --approve $LaunchApproval
```

脚本仅无参数启动核对过的本地 EXE，不通过 shell，不主动提权。程序自身的启动行为和设置仍由软件决定。`started` 只表示系统创建了进程。若程序退出、转交已有实例或要求提权，请在桌面核实实际主窗口及其 PID。启动审批不能用于采集。独立脚本对应参数为 `-LaunchOnly -Tool HDTune -Executable <EXE绝对路径> -ExpectedExeSHA256 <摘要>`。

[HD Tune 官方版本记录](https://www.hdtune.com/)提到 Pro 版支持命令行快速错误扫描、列出设备和自动保存截图。[版本功能对照](https://www.hdtune.com/download.html)将命令行支持列为 Pro 功能。[Victoria 官方发布记录](https://hdd.by/victoria/)介绍了截图命名等设置。Victoria 当前由操作者启动测试并配置日志导出，程序不会按屏幕坐标点击。已由专业软件自动保存的截图和日志可直接走[原件导入](DISK-IMPORT.md)。

## HD Tune Pro 只读检测与自动归档（实验性）

仅限 Windows 本机 CLI。参照[厂商安装包](https://www.hdtune.com/download.html)中 `HDTunePro.pdf` 第 39–40 页，6.10 版所附手册标为 6.00。设备参数表使用 `/DRIVE`，另一个示例使用 `/DISK`。这里仅使用参数表写法。未用真实 Windows 客户端或实盘验证，不保证所有许可、界面语言和驱动可用。若有未备份数据、严重 SMART 风险或设备不稳定，优先保全数据，避免长时间读测。

请关闭其他 HD Tune 实例。核实专业工具中从零开始的设备序号 `$VendorIndex`、Windows 的 PhysicalDrive 编号 `$PhysicalIndex`、物理盘序列号 `$Serial` 以及可信安装程序目录内 EXE 的 SHA-256。两个编号各自核对，不能由盘符或另一个编号推断。输出必须是另一物理盘上的全新私有目录，父目录已存在。只对本次授权目标执行。

```powershell
$test = @(
    'surface-hdtune', '--exe', 'C:\Tools\HDTunePro.exe',
    '--exe-sha256', $TrustedExeSHA256, '--drive', $VendorIndex,
    '--physical-drive', $PhysicalIndex, '--serial', $Serial,
    '--output', 'E:\Reports\test-001', '--count', '3',
    '--interval', '30', '--wait-log-seconds', '43200', '--pdf'
)
& .\data-recovery-cli.exe @test
```

预览只核验本地参数与程序，返回 `plan` 和 `approval`。确认版本、路径、签名状态、两个设备编号、序列号、只读操作和所有输出后，另行执行 `& .\data-recovery-cli.exe @test --approve $ReviewedApproval`。只有核对过的批准摘要可以传给 `$ReviewedApproval`。摘要本身不能证明用户同意。可在预览前加 `--quick` 请求抽样。默认不加该选项。

1. 核验 Windows SMART、目标序列号和输出位置。程序在新目录生成 `device-info.txt`，只有厂商 Info 文本中的唯一序列号也匹配才会继续。无法确认就停止。
2. 再次核对后调用固定的 `/FUNCTION:ErrorScan`、`/LOG` 和 `/START` 参数，记录新进程 ID。没有写入测试、擦除或自定义参数入口。保持软件可见，勿更换设备、切换页面或调整窗口大小。软件若弹出许可或提权对话框，需要操作者处理。
3. 前两张按间隔拍摄，第三张等待 `error-scan.txt` 通过稳定性与进度检查后拍摄。默认只拍最后一张。`captures` 保存截图和回执，`report` 保存归档与报告。再次核验 SMART、Info、错误扫描日志和归档。CLI 的 `captured` 只确认采集流程。`capture.result.logCoverage` 表示日志自述的进度，缺少终点时仍是 `unknown`。
4. 将 stdout 原样保存在另一个新文件里。单独保留 `probeSHA256`、`logSHA256` 与 `capture.result.import` 中的摘要。可按下文联合核验两目录。失败时保留已有原件。中断 CLI 会停止采集，已启动的专业软件可能仍在检测，请回到软件确认。无法核对 Info 或窗口时，使用下方的已打开窗口采集流程。

## 使用 CLI 连续采集并生成报告

将结果页留在可见、未最小化的主窗口中，核对型号、序列号、时间和扫描范围。先运行 `data-recovery-cli.exe surface-capture --list-windows`，根据 `tool` 和 `title` 选中目标，用返回的 `processId` 替换示例中的 `1234`。此命令只列出匹配窗口，不会截图。下例采集三张图，明确关联一份已经导出并关闭的日志，生成 HTML 和 PDF。两处输出均须是未开启同步、父目录已存在的新本地目录。没有可信日志时去掉 `--log` 和路径。只需 HTML 时去掉 `--pdf`。可加 `--exe-sha256` 核对专业工具的可执行文件。CLI 自动指定当前 CLI 程序及其摘要执行导入和独立复读核验。

```powershell
$selection = @(
    'surface-capture', '--tool', 'HDTune', '--pid', '1234',
    '--output', 'E:\Reports\capture-04',
    '--import-output', 'E:\Reports\review-04',
    '--count', '3', '--interval', '30',
    '--log', 'E:\Exports\lot-04.txt', '--pdf'
)
& .\data-recovery-cli.exe @selection
```

若需在结果就绪后拍最后一张，把 `--log` 设为尚不存在的导出路径，增加 `--wait-log-seconds 3600 --final-frame`。也可在桌面勾选“日志就绪后拍最后一张”。

预览不会采集或写文件。人工核对目标、窗口、日志、次数、间隔和输出目录后，把这次预览的 `approval` 设为 `$CaptureApproval`，单独执行以下命令。

```powershell
& .\data-recovery-cli.exe @selection --approve $CaptureApproval
```

`status=captured` 时请单独保存 `result.captureIndexSHA256`、`result.import.receiptSHA256` 和 `result.import.indexSHA256`。如果软件、进程、窗口句柄、尺寸、标题中的固定部分、已选日志内容或选项发生变化，原审批将失效。摘要不证明画面内容与预览时相同，采集期间不要切换页面或设备。

独立脚本也支持非交互审批。传 `-PreviewOnly -Json` 获取预览，把这两个参数换成 `-Approve <摘要> -Json` 执行。成功时 stdout 为单个 `data-recovery.capture-operation/v1` JSON，失败时请检查非零退出码和 stderr。不要让模型自动批准。

## 用独立脚本采集一次

在任务管理器的“详细信息”页核对目标进程 PID。下例中的 `1234` 和路径都要换成实际值。选择未开启同步的可信本地目录，父目录需已存在，目标子目录必须是新目录。避免使用网络盘、链接、重解析点或云端占位目录。

```powershell
pwsh -NoProfile -File .\scripts\capture-disk-window.ps1 -ProcessId 1234 -Tool HDTune -Output 'E:\Reports\lot-01' -PreviewOnly
pwsh -NoProfile -File .\scripts\capture-disk-window.ps1 -ProcessId 1234 -Tool HDTune -Output 'E:\Reports\lot-01'
```

使用 Victoria 时设置 `-Tool Victoria`。`-PreviewOnly` 只列出进程、可执行文件、主窗口及本地签名检查结果，不获取图像或创建目录。若已从可信渠道获得程序 SHA-256，可以增加 `-ExpectedExeSHA256` 及已知的 64 位十六进制摘要，匹配失败会中止。核实预览和当前界面后，在交互式控制台按提示输入完整确认词，例如 `CAPTURE HDTune 1234`。

脚本核对名称、可用的产品信息、标题、主窗口句柄、进程身份和窗口状态。使用 [PrintWindow](https://learn.microsoft.com/en-us/windows/win32/api/winuser/nf-winuser-printwindow) 请求该窗口自身绘制内容。窗口隐藏、被模态框阻塞、最小化、无响应、身份不符、尺寸变化、图像近乎空白或 PNG 超限时拒绝保存。此 API 是同步调用，目标失去响应时可能需要等待。部分版本的程序名、标题、本地化界面或硬件加速渲染可能不受支持。失败时可使用专业软件自己的导出功能并保留原始日志。不要重命名无关程序绕过检查。

## Windows 离线自检

在解压目录用 PowerShell 7.2 或更高版本运行。测试只创建并采集自有测试窗口，通过动态百分比标题、第一帧后生成的合成日志和日志就绪后采集的第二帧验证归档、生成 PDF 和篡改拒绝。测试不会启动 HD Tune 或 Victoria，也不读取硬盘扇区。实际采集厂商软件前仍需核实软件版本和设备。

```powershell
pwsh -NoProfile -File .\scripts\test-capture-disk-window.ps1 -Cli .\data-recovery-cli.exe -RequirePDF -Window
```

## 检查单份日志

可先用 `surface-log-check` 只读检查一份本地原始日志。它与导入使用相同解析器，不创建报告目录，不访问日志中提到的硬盘，也不会调用专业软件。

```powershell
.\data-recovery-cli.exe surface-log-check --format victoria 'E:\exports\disk01.log'
```

`--format` 可选 `auto`、`hdtune` 或 `victoria`，默认 `auto`。支持 UTF-8 和带 BOM 的 UTF-16 文本、CSV、JSON，最大 16 MiB。命令返回原件的 `sha256`、解析字段 `external` 和 `coverage`。退出码为 0 仅表示本次检查完成，脚本应单独核对覆盖状态。

| coverage | 日志中可以确认的内容 | 等待新日志时 |
|---|---|---|
| `reported-end` | 日志声明进度达到 100% 或最后位置等于本次目标终点，未识别到相反记录 | 至少稳定 1 秒 |
| `unknown` | 缺少能够核对终点的进度或位置 | 至少稳定 5 秒，归档仍标明完成情况未知 |
| `incomplete` | 进度不足、最后位置未到终点，或识别到运行、暂停、中止或设备断开状态 | 等待更新，超时后不自动关联 |
| `conflict` | 到达终点的宣称和未完成记录相互冲突 | 等待更新，超时后不自动关联 |

可解析的既有日志允许按原样归档，包括中途停止的记录。检测工具的 `100%` 仅对应所选范围，无法证明整盘覆盖或设备合格。不同版本和语言的中止提示可能无法识别，分享报告前仍需复核原文。

## 等待尚未导出的日志

桌面端勾选“等待新导出的日志”，填写将要生成的绝对路径和最长等待秒数。CLI 在 `--log` 之外增加 `--wait-log-seconds`。独立脚本对应 `-Log` 和 `-WaitLogSeconds`。例如在 PowerShell 中预览下面的采集计划。

```powershell
$planArgs = @('surface-capture','--tool','Victoria','--pid','1234',
  '--output','E:\evidence\frames01','--import-output','E:\evidence\report01',
  '--count','6','--interval','30','--log','E:\exports\disk01.log',
  '--wait-log-seconds','600','--pdf')
.\data-recovery-cli.exe @planArgs
```

两个输出目录和日志文件在预览和确认时均须尚不存在，父目录须已存在。人工核对窗口和目标后，将预览返回的摘要作为 `--approve` 的值追加到同一条命令。启动采集后，再让专业软件将本次日志导出到指定文件。只检查指定的新路径。默认在最后一帧采集后开始等待，超时可设为 2–86400 秒。请保留专业软件的主窗口，直到日志接收并开始导入。

- 文件须为非空普通文件。脚本复核修改时间、SHA-256 和可读性，用锁定的文件句柄核对实读摘要及解析结果。选择的 CLI 或桌面程序须支持 `surface-log-check`。无法解析时等待内容更新。已识别出标题进度且尚未到达 100% 时也会继续等待。
- 若窗口和日志都明确标出序列号，脚本会逐字符比对。等待期间若观察到同一路径中的序列号、LBA 范围变化，已识别的进度或位置倒退，或先前识别的这些字段消失，将停止关联。没有明确序列号时仍依赖操作者确认。脚本不会用同目录的另一份文件补齐。
- 文件稳定不保证导出结束。没有进度字段的周期性日志仍可能在停写期间被归档，请优先使用专业软件的最终导出。此类日志需将超时设为大于 5 秒，并预留写入及检查时间。超时保留已保存的截图，不生成关联成功的回执。

### 等日志就绪再拍最后一张

CLI 可在上面的 `$planArgs` 加入 `--final-frame`。独立 PowerShell 脚本的对应参数为 `-FinalFrame`，确认词会在末尾加上 `FINAL`。必须同时指定等待时间和新日志路径。时序会绑定到计划的 `finalFrame` 字段，变更后应重新预览和确认。

```powershell
$finalArgs = $planArgs + '--final-frame'
.\data-recovery-cli.exe @finalArgs
# 人工核对本次预览并把对应审批摘要赋给 $FinalApproval 后再执行
.\data-recovery-cli.exe @finalArgs --approve $FinalApproval
```

只拍一张时先等待日志，然后拍照。选择多张时，前 N−1 张按设定间隔采集，随后立即等待日志。日志就绪并锁定后拍第 N 张，最后两帧间不再额外等待固定间隔。上面的六张示例会先拍五张，第六张等日志。窗口仍须存在且身份不变。若只拍一张且等待超时，脚本不会拍图或创建截图目录。多张时保留已经采集的原件。

最后一帧的 JSON 旁证标明 `finalFrame=true`、`logReadyUTC`、`logSHA256` 和 `logCoverage`。联合核验还会检查该帧记录的时间不早于日志就绪时间，并比对索引和回执。该顺序只能说明采集时机，`unknown` 仍表示测试完成情况未知。

## 事后联合核验

独立保留返回的 `result.import.receiptSHA256`，或桌面显示的导入回执摘要。使用回执同时核查采集目录和报告目录。此步骤无需重新打开硬盘或运行第三方软件。

```powershell
.\data-recovery-cli.exe surface-verify --capture 'E:\evidence\frames01' --receipt-sha256 $ReceiptSHA256 'E:\evidence\report01'
```

成功时 `captureVerified`、`intact`、`pinned` 均为 true。CLI 和桌面采集在完成前也执行该核验。涵盖原始 PNG、每帧旁证、截图索引、已归档的日志副本、关联关系、导入索引及 HTML 和可选 PDF。不会跟随旁证中的文件路径访问其他位置。核验不能证明截图中的测量真实或设备选择正确。

## 连续采集与本地自动导入

`-Count` 可选 1–64 张，默认 1 张。每次写完文件后等待 `-IntervalSeconds` 再采集下一张，可设 1–3600 秒，默认 30 秒。全部间隔合计不超过 24 小时，不含渲染、写盘和导入时间。窗口身份和尺寸须保持稳定。间隔期间脚本约每秒复核窗口一次，等待日志时继续检查。每次只记录当时的窗口，不自动更换硬盘或切换页面。

- `plan.titlePolicy=single-percent-v1` 允许标题中一个独立的 0–100% 数值变化，例如 `Victoria D: SN: EXAMPLE [9.5%]` 中的 `9.5`。支持整数及最多三位小数，可用点或逗号分隔。其余文字、盘符、序列号、括号和空格逐字符绑定审批。执行时一旦观察到进度倒退就停止。预览和执行是两次调用，独立审批摘要无法检测两次调用之间是否曾重新开始。
- 多个百分数、紧贴序列号或标注为健康度、损坏率等的数字，以及无法安全判别的格式采用 `exact`，标题变化后停止。标题变化、进程退出、主窗口更换会阻止继续采集或关联。
- 若软件只在窗口内部切换设备而不改变标题和句柄，或两次检查之间切换后又切回，脚本无法可靠识别。请把同一设备的同一轮检测留在前台，核对每张截图。

只需要三张图时，在单次命令中加 `-Count 3 -IntervalSeconds 30` 即可。要在最后一张保存后自动汇总，可在本机交互式 PowerShell 使用下面的参数。先把 `$TrustedCliSHA256` 设成独立可信渠道确认的 CLI 可执行文件 SHA-256，替换 PID、路径和工具名。CLI 程序摘要与专业软件摘要各自独立。

```powershell
$plan = @{
    ProcessId = 1234
    Tool = 'HDTune'
    Count = 3
    IntervalSeconds = 30
    Output = 'E:\Reports\lot-02'
    ImportCLI = 'C:\TrustedTools\data-recovery-cli.exe'
    ExpectedCliSHA256 = $TrustedCliSHA256
    ImportOutput = 'E:\Reports\review-02'
    Log = 'E:\Exports\lot-02.txt'
    PDF = $true
}
& .\scripts\capture-disk-window.ps1 @plan -PreviewOnly
& .\scripts\capture-disk-window.ps1 @plan
```

- 自动导入必须同时提供本地 CLI 的绝对路径、已核对的摘要，以及独立于截图目录的新报告目录。预览仅检查参数、文件摘要、窗口与采集计划。正式执行时，示例对应的确认词是 `CAPTURE HDTune 1234 X3 IMPORT ATTACH`，以实际提示为准。请确认本地可执行文件及其目录可信。
- 不加 `-WaitLogSeconds` 时，`-Log` 只能选一份事先导出并已关闭的原始日志，最多 16 MiB。脚本在操作期间持有只读文件句柄。请勿使用仍在写入的日志。启用此参数即表示操作者确认所有截图都对应这份日志，脚本先导入日志，再逐张使用 `--attach 2=1`、`--attach 3=1` 等建立人工关联。若不能确认，请省略 `-Log`，只导入原图。旁证 JSON 不作为测量日志传给 CLI。
- 默认生成 HTML。可选 `-PDF` 另存 PDF，依赖 CLI 支持的本地浏览器打印环境。单张原图最多 16 MiB、边长最多 8192 像素、像素总数最多 16 × 1024²。自动导入的一批最多 96 × 1024² 像素，超过时请减少张数。
- 脚本使用指定 CLI 检查日志后执行 `surface-import`，核对每份原件的 SHA-256、来源标记与关联，再用返回的 `indexSHA256` 执行 `surface-verify`。日志预检单次最多 30 秒，并受剩余等待预算约束。导入和核验各最多五分钟。不会从截图识别分数、自动生成认证结论或将截图标成第三方已核实。

## 保存与核验

- 单张保留 `capture.png` 和 `capture.json`。多张使用 `capture-001.png`、`capture-001.json` 等连续编号。多张或启用导入时，全部采集完成才写入 `capture-index.json`，包含每张原图和旁证文件的 SHA-256。导入并复核成功后另存 `capture-import.json`，包含采集索引、导入索引、HTML、可选 PDF、CLI 和所选日志的摘要。有日志时，CLI 的 `result.logCoverage`、截图索引和导入回执中的 `logCoverage` 记录解析状态，延迟接收还会在截图索引写入 `observedStableMS`。请在独立可信位置保存返回的 `captureIndexSHA256` 与 `import.receiptSHA256`。
- 若窗口状态改变或 Ctrl+C 打断序列，脚本不会自动导入残缺序列。捕获异常时会尝试保存 `capture-interrupted.json`，列出停止阶段、已保存帧数及哈希。强制结束进程、断电或输出盘断开时可能无法保存该文件。该记录不能作为成功凭据。脚本不会清空已保存的文件，也不会自动重试。保留原件，检查每张图片及对应记录，并为下一次操作选择新目录。若仅导入或 PDF 阶段失败，可改用下方手动命令或[外部报告导入说明](DISK-IMPORT.md)重试。
- 旁证含本机路径、窗口标题和进程信息，分享前请检查隐私。以下以单张为例。

- `capture.png` 保留窗口请求返回的尺寸和像素，不缩放、不加水印。空白检测是启发式检查，采集后仍须人工检查结果区是否完整、可读，是否包含不应披露的信息。
- `capture.json` 保存本机 UTC 时间、进程启动时间、PID、窗口句柄、执行计划中的标题、绘制前后实读的原始标题 `titleBefore` 和 `titleAfter`、程序路径、版本、可执行文件 SHA-256、本地签名状态、图像尺寸和 SHA-256。程序签名检查使用 [WinVerifyTrust 的本地缓存模式](https://learn.microsoft.com/en-us/windows/win32/api/wintrust/ns-wintrust-wintrust_data)。`passedOfflinePolicy` 表示本机离线策略通过，`signatureNotFound` 表示未找到签名，`notVerified` 表示未通过或本机缓存不足。离线结果不代表已联网核对最新吊销信息。
- 仅在脚本成功退出且两个文件齐全时使用这份记录。把原图、旁证 JSON 和原始软件日志一同留档，并在独立可信位置保存它们的摘要。以下命令先对比图像哈希，再将 PNG 导入新报告目录。

```powershell
$dir = 'E:\Reports\lot-01'
$meta = Get-Content -LiteralPath "$dir\capture.json" -Raw | ConvertFrom-Json
if ((Get-FileHash -Algorithm SHA256 -LiteralPath "$dir\capture.png").Hash -ne $meta.sha256) { throw 'PNG hash mismatch' }
.\data-recovery-cli.exe surface-import --output 'E:\Reports\review-01' --pdf "$dir\capture.png"
```

`capture.json` 是独立旁证，不作为测量日志导入。需要把图像与某份原始专业软件日志关联时，见 [导入说明](DISK-IMPORT.md) 的 `--attach` 示例。窗口和可执行文件信息有助于复核来源，截图与未签名的旁证仍可同时被替换，也不能证明扫描确实完成、测量真实或设备合格。

## 离线验收

从源码构建本地 CLI 后，在 Windows 桌面可执行以下测试。测试仅创建并采集自己的中性彩色窗口，使用合成输入验证导入、PDF、原件哈希和篡改识别。正式 CLI 还须拒绝将该中性窗口当作专业软件。测试不会启动 HD Tune 或 Victoria，也不替代真实设备和软件版本的兼容性验收。

```powershell
pwsh -NoLogo -NoProfile -NonInteractive -File .\scripts\test-capture-disk-window.ps1 -Cli .\build\bin\data-recovery-cli.exe -RequirePDF -Window
```

非 Windows 环境可省略 `-Window`，保留 `-RequirePDF` 仍会使用本机 Chrome、Edge 或 Chromium 生成和校验真实 PDF。测试脚本需与当前 CLI 配套使用。

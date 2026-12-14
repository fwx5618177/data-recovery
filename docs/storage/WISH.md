# 存储助手

桌面首页点击 **存储助手**，输入一句话，先看计划，再选来源。命令行入口为 `data-recovery-cli wish --help`。桌面应用和 CLI 共享 Go 检索、盘点及加密逻辑，AI 只能提出任务类型与原文中的关键词。读测、写入和上传各有独立的程序入口。

## 谁来理解需求

| 入口 | 输入与权限 |
| --- | --- |
| 离线规则 | 默认。支持常见中文和部分英文表达，模糊请求需要补充信息。 |
| 本机 Ollama | 选择可信的本地模型后，程序向固定回环地址 `127.0.0.1:11434/api/chat` 发送需求文字、分类规则与响应约束。没有可配置的远程主机，不跟随重定向，不发送扫描记录、密码或文件内容。 |
| MCP 客户端 | 由用户现有的 AI 客户端选择模型。客户端会看到传给它的内容和工具返回值，可能使用远程模型。按最小范围授权。 |

本机接口采用 [Ollama 结构化输出](https://docs.ollama.com/capabilities/structured-outputs)。程序限制返回字段为 `kind` 和 `keywords`，拒绝命令、路径参数、工具调用和重复字段。模型提议与已识别任务冲突时要求澄清。本机模型服务由操作者提供，请核对其自身是否联网。不要在自然语言中填写密码、密钥或敏感内容。

```sh
data-recovery-cli wish plan --text '我的D盘误删了几份去年创建的年报'
data-recovery-cli wish plan --model YOUR_LOCAL_MODEL --text '找回误删的“经营年报.csv”'
```

`plan` 不开盘、不写入文件。`digest` 标识具体计划或审核清单。改变来源、目标、清单或策略后先重新预览。摘要用于检查变化，本身不提供用户身份认证。

## 一、从删除线索到选定恢复

以下示例为类 Unix 终端。先准备独立的报告父目录和可信镜像。首次扫描加 `--source`，报告必须尚不存在。已有报告时省略该参数，避免重复扫盘。`review.json` 也要使用新的文件名，避免重定向覆盖原记录。

```sh
set -C
data-recovery-cli wish find --source /images/D.img --report /reports/scan.json \
  --text '我的D盘误删了几份去年创建的年报' > /reports/review.json
data-recovery-cli wish find --report /reports/scan.json \
  --text '找回误删的“经营年报.csv”' > /reports/refined.json
```

盘符是提示，不能从 D: 推断物理盘编号。Windows 选定逻辑卷时使用 `\\.\D:`。按当前本地日期计算“去年”，只对创建时间进行年份匹配。引号中的文件名按主干包含关系匹配，扩展名另行核对。不对正文执行模型语义搜索。明确符合的 `matches`、信息不足的 `alternatives` 和不可直接恢复的 `hints` 分组展示。每组最多列出 200 条，超出后缩小搜索范围。

若同名候选较多，在桌面勾选后展开 **只读核对所选文件正文**，或在终端指定要读取的 ID。只返回命中项与原因，不能将“未知”视为未命中。正文检索不会替用户勾选或恢复文件。详见[正文检索](../recovery/CONTENT-SEARCH.md)。

```sh
data-recovery-cli wish content --source /images/D.img --report /reports/scan.json \
  --review /reports/review.json --approve REVIEW_DIGEST --id FILE_ID --term 营业收入 --term 净利润
```

核实候选及目标后，使用同一次 `wish find` 返回的 `digest` 与候选 `id`。不同文件即使同名也不能共用 ID。

```sh
data-recovery-cli wish recover --source /images/D.img --report /reports/scan.json \
  --review /reports/review.json --approve REVIEW_DIGEST --id FILE_ID --output /reports/recovered-01
```

可重复 `--id`。程序重新核对扫描报告、候选与来源指纹。目标必须是独立新目录，不允许绕过同盘保护。请对照 `selection.json`、`manifest.json` 和恢复摘要。指纹基于采样，不能证明每个扇区均未改变。元数据匹配不保证原内容可以恢复。

## 二、分析负载和扩容

```sh
data-recovery-cli wish storage --dir /data/work --dir /data/photos --days 180
data-recovery-cli wish storage --dir /data/work --load --offers offers.json
```

普通分析只读取选定目录的元数据。`--days` 默认 180，可改用 `--text '检查硬盘负载和180天未修改的冷数据'`。自然语言中的月和年按 30 和 365 天估算。修改时间只作为冷数据筛选条件。`--load` 获取系统可提供的设备标识、接口类型及短时 I/O 计数器，覆盖所属卷或设备，不能代表长期峰值。相同设备不能重复加总。缺少指标会返回原因，不会填零。

扩容参考线按所选目录逻辑字节数加 25% 余量，估算新增一份独立副本所需空间。真实选型还需核对设备接口、槽位、冗余需求及增长周期。没有默认联网购物或下单。可由授权的搜索工具取得当期真实报价，按下列格式传给 `--offers`。仅保留过去七天内、达到参考容量且币种一致的记录，按商品标价升序。请核查卖家、库存和链接，程序没有访问商家页面。

示例只说明字段，示例域名与价格不是真实行情。

```json
[{"product":"示例型号","bytes":4000000000000,"priceCents":123456,"currency":"CNY","observed":"2026-01-01T00:00:00Z","url":"https://example.invalid/product"}]
```

### 持续观测和扩容预测

`wish monitor` 默认只做一次元数据观测。下例保持前台进程运行，每轮完成后等待 24 小时，共记录七次。要求一个位于被统计目录之外的新目录，在不支持硬链接的文件系统上，程序会独占创建样本后回读核验。按 Ctrl+C 停止，保留写完的样本。中断写入的暂存文件不参与分析。已发布的样本若不连续、摘要错误或混入额外文件，分析会停止。也可在已有的本地计划任务中每天执行一次，分别使用新的输出目录。

```sh
data-recovery-cli wish monitor --dir /data/work --days 180 --samples 7 --interval 24h --load --output /reports/week-01
data-recovery-cli wish trend --history /reports/week-01 --months 12 --offers offers.json
```

`--samples` 为 1–4096，重复观测的间隔为 1 分钟至 31 天。单次观测不传 `--interval`。`--load` 仅在每次盘点时短时采样，报告中的最大值是单次最忙设备的读写合计。它没有连续记录每个应用的读写。文件系统的最后访问时间可延迟、停记或受备份影响。程序按最近、较早、未知三类汇总，归档继续按修改时间筛选。

`--history` 可重复提供同一台机器的目录，共需 2–4096 次观测。目录身份与天数阈值必须一致。记录含统计值、时间与范围摘要，不保存明文路径和文件名。摘要只能发现意外变化。首尾至少相隔 24 小时且全部观测无跳过项时，将净增长按每月 30 天线性估算，负增长按零处理。规划周期为 1–60 个月，默认 12 个月，另留 25% 空间。不满足条件时 `projected=false`，仅根据最后一次观测估算。

### 可选的联网报价

`wish market` 是显式联网命令，使用 [eBay Browse API](https://developer.ebay.com/develop/api/buy/browse_api)。通过本机凭据管理器注入具有 Browse 权限的应用访问令牌 `DR_EBAY_TOKEN`。不将令牌交给 AI。下面的脚本使用全新的输出文件，查询成功后才继续。此示例默认查询美国站，不下单。可显式选择 `--market US|UK|AU|CA`，对应美元、英镑、澳元和加元。一次只比较一种货币，不自动折算汇率。

```sh
set -C
data-recovery-cli wish market --type hdd --tb 8 > new-offers.json &&
data-recovery-cli wish storage --dir /data/work --offers new-offers.json
```

仅发送选择的 `hdd` 或 `ssd`、1–128 的整数 TB 容量、固定搜索参数及鉴权信息。请求前 50 个结果，挑选标题出现唯一匹配容量的全新一口价商品。返回所选市场的商品标价和抓取时间，不计税费、运费和优惠。标题与商品链接均来自卖家或平台，容量与单件属性仍需核实。无法证明商品真伪、实际库存或兼容性。国内商城等其他来源可按上面的 JSON 格式导入。报价链接只作数据使用。

## 三、加密归档与还原

```sh
data-recovery-cli wish storage --dir /data/work --days 180 \
  --part /one/vault-01 --part /two/vault-01 --part /three/vault-01
```

带 `--part` 会读取候选正文计算 SHA-256，清单包含相对路径和内容摘要。先核对范围、三个新目录与 `approval`。不在聊天或命令行参数填写密码。下方 `secret-provider` 是本机密码管理器输出单行密钥的占位符，需替换为已经配置的受保护命令，也可以在桌面端密码框输入。

```sh
secret-provider | data-recovery-cli wish archive --dir /data/work --days 180 \
  --part /one/vault-01 --part /two/vault-01 --part /three/vault-01 \
  --approve APPROVAL_FROM_STORAGE --password-stdin
secret-provider | data-recovery-cli wish verify \
  --part /one/vault-01 --part /two/vault-01 --part /three/vault-01 --password-stdin
secret-provider | data-recovery-cli wish restore \
  --part /one/vault-01 --part /two/vault-01 --part /three/vault-01 \
  --output /restore/test-01 --password-stdin
```

创建或写入中断时检查 `status=incomplete`、`stage`、`createdDirs` 和 `createdParts`。若 `canRetryVerify=true`，三片已写完，可对原三目录重跑 `wish verify` 并比对 `digest`。其余中断请保留原文件，按提示重新核对。

**默认还原需三片及密码。** 若希望任意两片和口令即可还原，预览 `wish storage` 与执行 `wish archive` 时都加 `--redundant`。仍需写入三个不同目录，每个目标约需原文件总大小的一半及封装空间。切换模式后重新预览。新旧分片不能混用，旧版存档仍可核验和还原。冗余模式可只给 `wish verify` 或 `wish restore` 传两个 `--part`。请另行备份密码。

桌面主页进入存储助手，选择 **还原分片**，指定包含 `archive.dr3` 的两个或三个目录。先“只校验”，再另行选择输出位置、核对明文目标、重新输入密码并确认还原。归档内容、分片位置或目标父目录身份改变后需要重验。

归档保留全部源文件。云同步目录可能在本地写入时立即外发密文，需事先确认账户和目标。同步完成情况由对应客户端提供。直接 WebDAV 或 AWS S3 发布通过 `wish publish` 单独预览和批准。S3 可用 `--state DIR` 分段续传，单个加密片超过 4 GiB 时需要指定此私有进度目录。保留发布回执和配置，使用 `wish fetch` 取回并校验密文，见 [三云发布和下载](CLOUD-PUBLISH.md) 和 [本地加密格式及约束](STORAGE-ARCHIVE.md)。

## 四、专业工具截图和报告

在“扫盘与定级”选择“导入 HD Tune / Victoria”。保存真实 PNG、JPEG 截图及原始日志。Windows 可参阅 [指定窗口采集](../diagnostics/DISK-CAPTURE.md)。不制造软件截图，不根据截图或模型描述推断检测等级。需要指定对应关系时使用下列 CLI。

```sh
data-recovery-cli surface-import --output /reports/evidence-01 --pdf \
  --attach 2=1 victoria.log victoria.png
data-recovery-cli surface-verify --sha256 INDEX_SHA256 /reports/evidence-01
```

序号从 1 开始，`2=1` 表示第二项截图由操作者关联到第一份记录。`indexSHA256` 需要另行可信保存。校验能发现保存之后的变化，不能证明截图原本真实或客户一定接受报告。详见[导入与校验](../diagnostics/DISK-IMPORT.md)。

核验本程序的原生扫盘批次请使用 `surface-audit` 或 **扫盘与定级 → 核验原生扫盘报告和逐块日志**。核验前先确认批次完成，完整步骤见[原生读测核验](../diagnostics/NATIVE-AUDIT.md)。

## 五、给 AI 客户端的 MCP 配置

```json
{"mcpServers":{"storage":{"command":"/absolute/path/data-recovery-cli","args":["mcp","--root","/reports","--catalog","scan.json","--inventory","/data/work"]}}}
```

`--root` 是已有的专用报告目录。`--catalog` 是该目录内明确授权的一份原生扫描报告，客户端可能获得候选文件名与路径。`--inventory` 可重复，按顺序从 1 编号。两者都可省略。短时负载需要在启动端额外提供 `--allow-load` 和至少一个 `--inventory`，再由客户端明确传 `"load":true`。接口按设备或卷合并计数器，返回目录编号，不返回设备名。普通统计无须此权限。操作者可另加 `--offers /data/offers.json` 在启动时加载报价，之后 `storage_summary` 会向客户端提供符合当时日期与容量约束的报价和网址。更换报价需重启 MCP，不要传入含令牌的链接。物理盘及镜像读取另需 `--source`，见[读测接口](../diagnostics/DISK-SURFACE.md)。

| 工具 | 参数示例 |
| --- | --- |
| `wish_plan` | `{"request":"查找去年创建的误删年报"}` |
| `wish_candidates` | `{"request":"找回误删的年报.xlsx"}` |
| `storage_summary` | `{"directories":[1],"days":180}` |
| `surface_import` | `{"batch":"history-01","files":["victoria.log","victoria.png"],"attach":["2=1"],"pdf":true}` |
| `task_wait` | `{"batch":"scan-01","taskId":"启动时返回的 ID","seconds":5}` |
| `surface_audit` | `{"batch":"scan-01"}` |
| `surface_verify` | `{"batch":"history-01","sha256":"独立留存的64位摘要"}` |

摘要接口不返回库存文件名或文件正文。`capabilities` 返回 `commands`、`wish` 与 `mcpToolNames`，可在运行前核对功能。CLI 支持 `COMMAND --help` 和 `wish ACTION --help`。MCP 不提供任意命令、恢复写入、归档密码输入、云上传或购物付款工具。用户的 AI 若另有终端权限，仍应按 [storage-wish 技能](../../.agents/skills/storage-wish/SKILL.md) 执行审批流程。需要运行验证时执行 `make test-wish`。

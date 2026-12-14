# 通过 WebDAV 或 AWS S3 发布和取回加密归档

`wish publish` 和 `wish fetch` 是独立的可选 CLI 命令。先用 `wish archive` 在本地生成三片，保留原文件、三份 `archive.dr3` 和归档口令。默认恢复需要全部三片和口令。若归档时选择了冗余模式，`requiredParts=2` 表示任意两片加口令即可恢复。发布仍须提供完整三片。MCP 不提供发布、下载、云凭据或口令入口。

## 选择三个目的地

自行核实服务商、账户和存储区域彼此独立。程序只能检查三个主机名和凭据各不相同，无法证明实际运营方或底层存储互相独立。请使用已存在的专用目录，关闭公开分享，给每个目录分配独立的短期应用凭据，权限限于读取和创建。

三个目标可混用 HTTPS WebDAV 和 AWS S3。两者都要求支持条件创建和完整读取，配置文件名可自定。

### WebDAV 目标

仅支持明确保证 `If-None-Match: *` 原子条件创建的 HTTPS WebDAV 服务。先确认服务对不存在的对象返回 GET 404，成功新建返回 PUT 201，已有对象禁止覆盖，创建后支持立即完整 GET。服务若忽略条件头，客户端无法防止竞态覆盖。在未核实服务行为前请勿启用 `createOnly`。

将下例存为本地普通文件 `webdav.json`，替换三个示例网址。数组按归档内部编号 1、2、3 排列，命令行目录顺序不会改变映射。

```json
{
  "targets": [
    {"url":"https://dav.one.example/archive/","authEnv":"DR_DAV_ONE","createOnly":true},
    {"url":"https://dav.two.example/archive/","authEnv":"DR_DAV_TWO","createOnly":true},
    {"url":"https://dav.three.example/archive/","authEnv":"DR_DAV_THREE","createOnly":true}
  ]
}
```

- 配置最多 16 KiB。使用小写公共域名、默认 HTTPS 端口和以 `/` 结尾的目录。路径各段限英文字母、数字和 `._~-`，禁止相对跳转、百分号编码、URL 凭据、查询串和片段。
- `authEnv` 只接受 `DR_DAV_` 开头的独立变量名，后缀限 1–100 个大写英文字母、数字或下划线。由本地凭据管理器在正式发布时向进程注入完整的 `Bearer <令牌>` 或 `Basic <用户名:应用密码的标准 Base64>` 请求头值。Base64 可逆，不要把凭据放进配置、命令行、AI 对话、脚本或报告。
- 配置和三片均使用本地普通文件，文件与其直接父目录不要使用符号链接。发布时会核对打开的文件身份，拒绝显式 UNC 路径。在 Linux 和 macOS 上，配置和待发送分片的打开操作会拒绝链接替换，并避免等待命名管道写入端。
- 避免自动同步、网络挂载和云占位文件引起系统后台传输。服务器能看到加密片、对象名、归档标识、大小和访问信息。

### 可选的 AWS S3 目标

可将上述配置中任意一项替换为以下对象。数组总数仍为三项，所有主机、凭据变量名和各 S3 桶名都必须互异。将示例桶名、区域和目录前缀换成自己的值。使用临时会话凭据时填写三项变量名。

```json
{
  "protocol": "s3",
  "url": "https://your-cold-bucket.s3.us-west-2.amazonaws.com/archive/",
  "accessKeyEnv": "DR_S3_B_ACCESS",
  "secretKeyEnv": "DR_S3_B_SECRET",
  "sessionTokenEnv": "DR_S3_B_SESSION",
  "createOnly": true
}
```

- 仅支持下列商业区域的普通 S3 桶，形式为 `https://桶名.s3.区域.amazonaws.com/前缀/`。使用无点、长度 3–63 的小写桶名和默认 HTTPS 端口。前缀可以为空，路径字符限制同上。拒绝自定义端点、全球入口、路径式地址、预签名 URL、跨区域重定向、目录桶和访问点别名。不支持 S3 兼容厂商的自定义域名。
- 只允许指定 `DR_S3_` 开头的独立凭据变量名，后缀限 1–100 个大写字母、数字或下划线。请用本机凭据管理器注入访问密钥 ID、对应的秘密访问密钥和临时会话令牌，均使用原始值。临时 ID 以 `ASIA` 开头时必须提供 `sessionTokenEnv`。长期 ID 以 `AKIA` 开头时移除此配置字段。程序不会使用默认 AWS 凭据链、配置文件或实例元数据，也不自动刷新令牌。
- 默认使用不超过 4 GiB 的单次条件 PUT。超过此大小的 S3 分片需在发布时指定 `--state DIR`，启用下文的分段上传。上限按各加密片实际大小检查。使用标准 SigV4 签名，覆盖内容摘要、时间、临时令牌、查询参数以及创建最终对象时的 `If-None-Match: *`。请确保本机时钟准确。
- 发布需要目标前缀下对象的 `s3:GetObject` 和 `s3:PutObject`。仅取回已有对象通常只需 `s3:GetObject`。使用额外加密策略的桶可能还要求相应密钥权限。程序不会列桶。若缺少相应的 `s3:ListBucket` 权限，服务可能对不存在的对象返回 403，程序会停止，绝不会把 403 当作对象不存在。请提前按服务策略核实缺失对象可返回 404。
- S3 条件 PUT 仅接受 HTTP 200 成功状态，WebDAV 仅接受 201。遇到 409、412、3xx 或拒绝访问时停止，不自动重定向或强制覆盖。两种协议都要按原主机和对象路径 GET 回读并核对内容。请确认桶策略、存储类型和账户能够立即读取相应对象，避免将需要额外解冻流程的对象作为唯一备份。

可配置的区域代码如下。

```text
af-south-1 ap-east-1 ap-east-2 ap-northeast-1 ap-northeast-2 ap-northeast-3
ap-south-1 ap-south-2 ap-southeast-1 ap-southeast-2 ap-southeast-3 ap-southeast-4
ap-southeast-5 ap-southeast-6 ap-southeast-7 ca-central-1 ca-west-1
eu-central-1 eu-central-2 eu-north-1 eu-south-1 eu-south-2 eu-west-1 eu-west-2 eu-west-3
il-central-1 me-central-1 me-south-1 mx-central-1 sa-east-1 us-east-1 us-east-2 us-west-1 us-west-2
```

## 先预览，再明确批准

下面的 `read-archive-password` 指代自己的本地密码管理器读取命令，替换后再执行。它需向管道输出一行 12–1024 字节的归档口令并关闭管道。不要直接在终端输入口令。

```sh
read-archive-password | data-recovery-cli wish publish \
  --part ./part1 --part ./part2 --part ./part3 \
  --config ./webdav.json --password-stdin
```

预览对三片做本地全量认证，不读取云凭据，不请求服务器。检查 `status=preview`、`archiveId`、各片编号、主机、对象名、字节数和 SHA-256，并对照本地配置核实目录。`targetSha256` 是完整对象 URL 的 SHA-256。报告省略本地路径、远端目录和凭据。

`approval` 绑定本地归档及分片路径、内容、对象、三项目标的协议、配置和凭据变量名。凭据值可轮换，请另行确认其所属账户。仅在逐项核对后，将本次预览的 64 位十六进制摘要设为 `APPROVAL` 并执行以下命令。不要让模型自动批准。

```sh
read-archive-password | data-recovery-cli wish publish \
  --part ./part1 --part ./part2 --part ./part3 \
  --config ./webdav.json --password-stdin --approve "$APPROVAL" > publish-result.json
```

## 验证、重试与恢复

每次正式发布重新全量验证本地三片和审批摘要，确认三个凭据格式有效后按序操作。先 GET 已有对象，内容完全相同就跳过，任何差异都会停止。只在 GET 404 后尝试创建。每块数据在发送前对照本地认证结果校验，创建后立即 GET 全量复读，核对长度和 SHA-256。仅允许直连公网 HTTPS，禁用环境代理和自动重定向，单个请求超时两小时。可用 Ctrl+C 取消。上传和复读可能产生流量费用。

请保存标准输出中的 JSON 回执。发布过程中取消或遇到网络错误时，CLI 以退出码 1 返回部分回执，错误原因写入标准错误。发布前的本地认证或审批失败会返回退出码 2。除明确指定的本地分段记录外，程序不自动保存回执。强制结束进程或断电可能来不及收到回执。

- `verified` 表示三片均已读回核实。单片的 `already_verified` 表示已有对象一致，跳过上传。
- `incomplete` 表示发布未完成。单片的 `blocked` 表示本次未发 PUT，`unverified` 表示可能已经写入但未确认，`planned` 表示尚未处理。保留本地原件和远端已写对象，命令不会删除任何一方。
- 修复网络或权限后按相同配置重试，已匹配的对象会被复核并跳过。发现冲突时另选新的空目录，重新预览并审批。校验只证明当时读回的一致性，无法保证长期可用性。

## S3 分段上传与续传

先准备一个已存在、独立、空白且仅本人可读写的本地目录，例如 `./publish-state`。避开云同步目录。加上 `--state` 后，配置中的所有 S3 目标都使用分段上传。WebDAV 目标仍使用原来的条件 PUT。本地三份加密片的编号和恢复门槛不变。每一份分片在 S3 中最终仍是单个对象。

```sh
read-archive-password | data-recovery-cli wish publish \
  --part ./part1 --part ./part2 --part ./part3 \
  --config ./targets.json --state ./publish-state --password-stdin
```

核对分片、配置、`stateBinding` 和各 S3 目标的 `segmentBytes`。正式发布时在同一条命令末尾追加 `--approve "$APPROVAL"`，保存本次的新回执。首次预览不会写入目录。审批绑定了进度目录的路径和身份，替换目录后必须重新审批。

- 每段默认 64 MiB，大对象自动增大至最多 5 GiB。根据 [S3 分段上传限制](https://docs.aws.amazon.com/AmazonS3/latest/userguide/qfacts.html)，每个对象最多 10,000 段，支持最多 53,687,091,200,000 字节。文件按块读取，内存不会随对象整体大小等比例增长。
- 进度目录保存 `.dr-s3.lock` 和每个已启动 S3 上传的 `s3-part-N.upload`。上传编号用归档口令派生的独立密钥认证加密，绑定本次审批和分片编号，不保存云凭据。不要改动、复制或删除活动中的记录或锁。请勿在多台机器上同时处理同一上传。
- 按 Ctrl+C 会停止当前请求，保留服务端已接收的分段。续传时使用同一进度目录、配置、本地分片、口令和发布审批重新执行。程序先重新认证本地归档，再通过 [ListParts](https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListParts.html) 分页核对该次上传已有分段的编号、长度和 SHA-256，只发送尚缺的段。需要 `s3:ListMultipartUploadParts` 权限。遇到摘要冲突会停止，不覆盖该段。服务端已删除上传记录且最终对象也不存在时，请使用新的进度目录重新预览并审批。
- [完成分段上传](https://docs.aws.amazon.com/AmazonS3/latest/API/API_CompleteMultipartUpload.html)时使用带签名的条件创建，解析 HTTP 200 中的 XML 错误，随后全量复读。S3 对象超过 4 GiB 时分 256 MiB 范围读取，检查响应范围和同一 ETag，最后核对完整 SHA-256。下载使用相同的检查。取回文件无需进度目录，下载中断仍需指定新的本地输出目录。

### 单独清理未完成的 S3 上传

暂停后保留的分段可能持续计费。确定不再续传时，先等待写入进程停止，再按分片编号预览取消。以下示例只针对第 2 份加密片的未完成上传。

```sh
read-archive-password | data-recovery-cli wish publish \
  --part ./part1 --part ./part2 --part ./part3 \
  --config ./targets.json --state ./publish-state --password-stdin --abort-part 2
```

核对 `status=abort_preview`、`abortPart`、`uploadSha256` 和对应对象。仅在确认后追加 `--approve "$ABORT_APPROVAL"`。取消需要新的审批摘要和对应目标的 `s3:AbortMultipartUpload`、`s3:ListMultipartUploadParts` 权限。只会请求清理本次记录中的单个上传编号，不会删除已完成对象或扫描整个桶。其他编号需各自单独审批。

`aborted` 表示服务已报告指定上传不存在。`abort_unverified` 表示尚不能确认，请检查权限、进程和费用，再决定是否重试。根据 [AbortMultipartUpload 说明](https://docs.aws.amazon.com/AmazonS3/latest/API/API_AbortMultipartUpload.html)，仍在传输的分段可能需要再次清理。若发起上传的响应中断、进度文件写入失败或记录丢失，工具不会猜测上传编号。请在控制台按原桶、对象和时间独立核实，或由管理员配置限于专用前缀的未完成上传清理策略。确认无待续传或待清理项后，再自行保管或清理本地进度目录。

## 从发布回执取回加密分片

保留正式发布命令输出的 `publish-result.json`，把它和 `webdav.json`、审批摘要备份到独立可信位置。示例中的重定向文件须预先确认不存在，避免覆盖旧回执。回执中的 `archiveSha256` 绑定了本地归档校验结果，包括分片路径，回执本身不公开这些路径。审批摘要用于核对内容变更，不是数字签名。请用自己的可信记录核实发布审批值，不要接收陌生人提供的回执和服务配置。

下载按发布时的原始配置核对协议、三个端点、路径、顺序和凭据变量名。云令牌可以轮换，建议只授予相应对象的 GET 读取权限。配置中的 `createOnly` 保持原值。下载只用 GET，不会上传、列目录、删除或修改云端对象。没有任意 URL 参数。缺少 `archiveSha256`、`requiredParts` 的早期回执无法重新计算原发布审批，请在保有原三片时重新预览发布并确认，复读一致的对象会自动跳过上传。也可按旧回执手动下载，每片各放在独立目录并重命名为 `archive.dr3`，再运行 `wish verify`。

先离线预览，不需要密码、云凭据或网络，也不会创建输出目录。输出必须是本地现有普通父目录下的新目录。

```sh
data-recovery-cli wish fetch --receipt ./publish-result.json \
  --config ./webdav.json --output ./retrieved
```

检查 `publishApproval`、原回执文件的 `receiptSha256`、归档 ID、主机、对象名、编号、字节数和 SHA-256。下载审批还绑定所选分片及新目录与父目录身份。核对无误后，将本次预览的 `approval` 设为 `FETCH_APPROVAL`。不能复用原发布审批。

```sh
read-archive-password | data-recovery-cli wish fetch --receipt ./publish-result.json \
  --config ./webdav.json --output ./retrieved \
  --approve "$FETCH_APPROVAL" --password-stdin
```

- 默认下载三片。仅限 `requiredParts=2` 的冗余归档，可在预览和正式执行两条命令中都加 `--number 1 --number 3`，仅访问指定的两项凭据和服务。若发布在第三片中断，回执中前两片都已核实，可显式选取 `--number 1 --number 2`。只能选择已复读成功的对象。
- 每片写入 `retrieved/part-N/archive.dr3`，按回执限制字节数并核对哈希。全量回读后再用口令验证归档、原编号、恢复门槛和每片摘要。下载不会展开明文。口令错误只能在下载完成后发现，可能产生流量费用。
- 整体 `verified` 才表示归档认证成功。`incomplete` 表示未完成，单片 `downloaded` 仅表示字节数和 SHA-256 已核对，`unverified` 表示当前片未核实，`planned` 表示尚未处理。失败或中断可能留下不完整文件，请保留原件。若仅口令错误，可在本地重跑 `wish verify`。重新下载请选择新的输出目录并重新审批。
- 确认需要展开明文后，在本地单独执行恢复命令。下例使用三片，若仅取回两片，删除未取回目录所对应的 `--part` 参数。

```sh
read-archive-password | data-recovery-cli wish restore \
  --part ./retrieved/part-1 --part ./retrieved/part-2 --part ./retrieved/part-3 \
  --output ./restored --password-stdin
```

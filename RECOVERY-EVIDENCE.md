# 文件恢复后的取证与校验

桌面端在恢复结果页显示“正在生成取证包”，待文件摘要、签名、报告和压缩包写完才显示完成。若附件生成失败，已恢复文件和文件记录仍会保留。可从“打开取证目录”查看本次附件，或在问题排除后用 CLI 独立重建。

## 在 CLI 中使用

```sh
data-recovery-cli evidence ./restored/manifest.json
data-recovery-cli evidence-verify ./restored/evidence-20261213-101500-EXAMPLE
```

第一条命令的来源应取自 `recover` 或 `scan-and-recover` 结果中的 `manifest`。重复恢复可能生成 `manifest-2.json` 等文件，请使用本次任务返回的实际路径。第二条命令中的示例目录应替换成第一条返回的 `directory`。两条命令都无需读取原盘。

- `evidence` 只校验清单标为 `success` 和 `partial` 的文件。每项必须位于清单所在目录或其子目录，且文件内容须与恢复写入时的 SHA-256 一致。原清单使用相对输出路径时，请保留原工作目录。
- 成功时，标准输出中的 `files` 为收录的文件数，`directory`、`signedManifest`、`bundle` 和 `report` 为实际路径。每次运行会独占一个新目录。报告和签名记录的是生成取证清单时的文件内容，文件是否完整请另查恢复清单的状态。
- `evidence-verify` 读取含 `custody.json` 的目录，检查清单摘要及每个文件的大小和 SHA-256。新目录还校验 Ed25519 签名与清单一致。请保持取证目录名称及其相对于恢复文件的位置。旧版直接把清单放在恢复输出目录的，可直接指定该输出目录。
- 退出码为零且 `status` 为 `complete` 时本次操作成功。旧版无签名清单的 `signatureVerified` 为 `false`。CLI 不验证 TSA 证书链，`tsaChainVerified` 为 `false`。失败时检查非零退出码和 `error`，不要依据目录存在判断成功。

## 独立校验

默认仅本机 Ed25519 签名。需申请外部时间戳时，在启动程序前将 `DATA_RECOVERY_TSA_URL` 设为指定的 HTTPS 服务地址，不含身份凭据、查询参数或片段。仅发送签名原文的 SHA-256 与随机数。指定服务未返回匹配响应时保留本地签名包并报告错误。

`evidence.zip` 包含签名原文、签名、公钥、已签名清单、验证脚本、说明和可选的 RFC 3161 响应。原始恢复文件及 HTML 报告位于包外。请妥善保存恢复文件，并通过独立渠道核对公钥指纹。

在可信环境解压并审阅脚本，准备 Bash、Python 3 和 OpenSSL 3 或更新版本。没有外部时间戳时运行第一条。附带时间戳时，按第二条指定独立获得的可信根证书，可另设 `TSA_CHAIN_FILE` 指定中间证书。

```sh
bash verify.sh
TSA_CA_FILE=/trusted/roots.pem bash verify.sh
```

脚本核对签名原文与清单、签名及公钥。若存在时间戳，脚本还会调用 `openssl ts -verify` 核实响应签名、可信证书链与摘要，以验证通过的响应内时间为准。只有签名验证通过且来源公钥可信，才能将结果归于该密钥持有者。请另外运行 `evidence-verify` 核实恢复文件本身。

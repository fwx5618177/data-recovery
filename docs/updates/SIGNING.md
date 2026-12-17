# 发行签名与手动灰度

本页供维护者使用。安装与升级见 [更新手册](UPDATES.md)，证书与公证见 [平台签名](RELEASE-SIGNING.md)，下载与差分格式见 [更新包说明](UPDATER-PAYLOAD.md)。

## 首次配置

正式发布要求 Ed25519 密钥对。私钥只交给签名步骤，桌面端和 CLI 在构建时固定公钥。未配置、密钥格式不符或公私钥不匹配都会阻止发布。GitHub Release 附带的公钥仅便于核对，使用前应通过独立可信渠道确认。

如需创建新的密钥对，请在受控的离线密钥目录执行下列命令。已有发行密钥的项目继续使用原密钥。

```sh
umask 077
openssl genpkey -algorithm Ed25519 -out release_priv.pem
openssl pkey -in release_priv.pem -pubout -out release_pubkey.pem
openssl base64 -A -in release_pubkey.pem -out release_pubkey.b64
```

在 GitHub Actions 的仓库设置中配置以下项目。

| 位置 | 名称 | 用途 |
| --- | --- | --- |
| Secret | `RELEASE_SIGNING_KEY` | 未加密的 PKCS#8 Ed25519 私钥 PEM，保留换行 |
| Secret | `RELEASE_PUBKEY_B64` | 完整公钥 PEM 的单行标准 Base64 |
| Variable | `UPDATE_INITIAL_ROLLOUT` | 发布时即生效的整数百分比 0–100，默认 100。首次小批推送前先设成 1 或 5 |
| Variable | `UPDATE_DELTAS` | 设成 `true` 才为安全、已签名的上一版生成差分，默认关闭 |
| Variable | `REQUIRE_PLATFORM_SIGNING` | 设成 `true` 时要求 Windows 和 macOS 平台签名均已配置 |
| Variable | `UPDATE_CONTROL_URL` | 可选的 HTTPS 控制服务根地址，不含凭据、查询参数和片段 |
| Secret | `UPDATE_CONTROL_PUBKEY_B64` | 可选的独立控制服务公钥。直接填 `update-control keygen` 生成的 `control.pub` 单行内容（32 字节公钥的标准 Base64），也接受整份公钥 PEM 的单行标准 Base64 |

`control.pub` 已完成编码，复制时去掉行末换行，不要再次编码。发行公钥仍仅接受完整 PEM 的 Base64。不部署控制服务时，最后两项都留空。配置其中任一项时必须同时正确配置另一项。部署后需在服务端通过 [update-control](UPDATER-CONTROL.md) 导入版本并调整策略。GitHub 手动策略工作流会明确拒绝这种配置。

发行私钥应只对受信任的版本标签及审批通过的维护操作开放。保护默认分支与 `v*` 标签，并在 GitHub 的 `update-policy` 环境设置必要的审核人。当前客户端固定单个发行公钥。换钥需单独协调存量用户和可信安装渠道，直接替换发布页公钥无法改变已安装程序的信任配置。

## 标签与产物

正式仓库为 [fwx5618177/data-recovery](https://github.com/fwx5618177/data-recovery)。GitHub Actions 从 `GITHUB_REPOSITORY` 读取仓库名，本地打包时使用 `RELEASE_REPOSITORY=fwx5618177/data-recovery`。维护分支或派生仓库请使用自己的仓库名和密钥。

保留旧仓库地址的重定向，避免占用旧名。已发布的 v3.0.0 至 v3.0.2 客户端仍会从旧地址检查更新。发布和回滚工具仅在校验这三个历史版本时兼容原地址，同一份清单的全部下载地址必须属于同一个仓库。请保留原始签名和清单。

`.github/workflows/release.yml` 由 `v*` 标签触发。格式先经过校验。

| 示例标签 | 客户端通道 | 渠道预发布项 |
| --- | --- | --- |
| `v3.0.0` | `stable` | `updates-stable` |
| `v3.1.0-beta.1`、`v3.1.0-rc.2` | `beta` | `updates-beta` |
| `v3.2.0-canary.1` | `canary` | `updates-canary` |

CI 只在构建工作区把 `wails.json` 的 `info.productVersion` 改成标签的三段数字。二进制中的更新版本保留完整标签。测试版和候选版都作为 GitHub 预发布上传，不占用正式版的 Latest 标志。

每版的签名清单包含五个桌面包和五个 CLI 包。以 `v3.0.0` 为例，Windows 文件为 `DataRecovery-v3.0.0-pc-amd64.exe`，macOS 为 `DataRecovery-v3.0.0-mac-arm64.zip`，Linux 为 `DataRecovery-v3.0.0-gnu-amd64.tar.gz`。CLI 使用 `disk-cli-v3.0.0-pc-amd64.zip` 等名称。Windows 和 macOS 分别提供 amd64、arm64，Linux 提供 amd64。新的文件名可避免旧客户端按系统名误选新安装包。首次迁移需手动安装。macOS 拖放安装用的 .dmg 和 Linux 的 .deb、.rpm 仅列入签名校验和，自动更新继续选择原来的桌面包。

发布工具对十个文件逐一校验平台、架构、可执行文件和归档布局。旧版本存在时，它首先验证该通道旧清单的原始签名、版本、仓库和文件名。开启差分时才下载旧版本包，并比对每份旧包的长度与 SHA-256。生成的差分必须小于新包并且能重建新包。暂停或撤回的旧版本不作为差分来源，后续新版本继续发布完整包并保留撤回名单。

`update-<channel>.json` 和 `SHA256SUMS.txt` 各自以原始字节签名。对应 .sig 是 64 字节原始 Ed25519 签名。CI 再用 OpenSSL 复核两份签名及所有文件摘要，先发布固定版本和安装包，再更新渠道预发布项中的 JSON 与 .sig。更新阶段按通道串行。仓库需要允许更新渠道预发布项的附件。若两次附件上传之间客户端读到不匹配的清单和签名，安装将停止，下一次检查可重新获取。版本发布页上的原始清单和签名应保持不变。

## 无服务器手动调整

### 1. 验证当前清单并取得序号

以下示例使用已认证的 GitHub CLI、OpenSSL 3 和 jq，在空目录操作。`trusted.pem` 是独立确认的发行公钥。

```sh
channel=stable
repo=fwx5618177/data-recovery
file="update-$channel.json"
gh release download "updates-$channel" -R "$repo" -p "$file" -p "$file.sig"
openssl pkeyutl -verify -pubin -inkey trusted.pem -rawin -in "$file" -sigfile "$file.sig"
jq '{channel,version,sequence,rollout,paused,revoked,minimumVersion,expiresAt}' "$file"
```

验证下载包时从对应版本页取得 `SHA256SUMS.txt` 和 `SHA256SUMS.txt.sig`，先运行以下验签命令，成功后再校验同目录中的下载文件。

```sh
openssl pkeyutl -verify -pubin -inkey trusted.pem -rawin -in SHA256SUMS.txt -sigfile SHA256SUMS.txt.sig
sha256sum --check --ignore-missing SHA256SUMS.txt
```

### 2. 提交一次有明确目标的操作

打开 Actions 中的 **Signed update policy**，选择 **Run workflow**，使用默认分支。指定 `channel`，把刚验证的 `sequence` 原样填入 `expect`。每次操作后重新取得序号。未使用的输入框保持空白。

| action | 其他输入 | 结果 |
| --- | --- | --- |
| `rollout` | `rollout` 填 0–100 的整数 | 更新固定分组的可见比例，保留暂停状态 |
| `pause` | 无 | 暂停当前更新 |
| `resume` | 无 | 恢复未撤回版本，沿用当前比例 |
| `withdraw` | `bad_version` 填当前完整标签 | 将该版本列入撤回名单并暂停，无替代版本时不主动降级 |
| `rollback` | `bad_version` 填当前完整标签，`target_version` 填同通道更早的安全标签 | 核对目标版本原发布页的签名、版本、通道和有效期，撤回当前版本并切回安全版完整包 |

可选的 `minimum` 填版本标签以设定最低版本，留空沿用原值，填 `none` 清除。最低版本不能高于目标版本。回退时原最低版本过高，需要在同一次操作中明确调整或清除。普通灰度设为 0 仍可能向低于最低版本或正在使用撤回版的用户提供必需更新。要暂停全部下发请用 `pause`。

例如先把 `UPDATE_INITIAL_ROLLOUT` 设为 `5` 再发布，观察正常后依次调至 25 和 100。静态渠道不收集升级结果，也不自动扩大范围。若发现异常，先暂停，在确认安全版本后回滚。已经安装坏版本的用户只有在当前版本被明确撤销时才允许按签名策略降级。离线、任务保护与用户模式依然生效。

### 3. 确认执行结果

工作流验证当前签名和 `expect`，更新签发时间、有效期及严格递增的序号。发布前再次逐字节核对线上清单和签名，上传后下载比对。摘要页会显示新序号。过期、重放、版本不匹配及撤回版重新启用均会被拒绝。渠道清单有效期为 365 天。过期后请通过新的、更高版本恢复渠道。不要通过手动改写 JSON 或删除撤回记录绕过验证。

## 本地核验

发布工具只处理本地文件，不执行上传。使用临时测试密钥及与发布目录隔离的演练目录。运行以下命令前应已通过安全方式提供所需环境变量。

```sh
go run ./cmd/update-manifest --check --repository fwx5618177/data-recovery --version v3.0.0
go run ./cmd/update-manifest --repository fwx5618177/data-recovery --version v3.0.0 --dir dist --rollout 5
go run ./cmd/update-manifest --policy rollout --channel stable --repository fwx5618177/data-recovery \
  --previous current --dir next --expect 12345 --rollout 25
go test -race -count=1 ./cmd/update-manifest ./internal/updater
actionlint .github/workflows/release.yml .github/workflows/update-policy.yml
```

`current` 需包含当前清单和原始签名，`next` 应是新建的空目录。差分生成和复核见 [更新包说明](UPDATER-PAYLOAD.md)。本地打包脚本 `scripts/package-disk-cli.sh` 在设置 `RELEASE_VERSION`、`RELEASE_REPOSITORY` 和 `RELEASE_PUBKEY_B64` 后会注入同一版本、渠道与公钥。未配置时保留开发构建。

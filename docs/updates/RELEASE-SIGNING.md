# 桌面程序与 CLI 的平台签名

发布顺序为构建桌面端和 CLI、平台签名并验证、打包、生成校验和与校验和签名。这里的证书用于操作系统的代码签名。更新器使用的 Ed25519 公钥及 `RELEASE_SIGNING_KEY` 仍需按项目发布流程管理。

`REQUIRE_PLATFORM_SIGNING` 允许 `true` 或 `false`。未设置时按 `false` 处理。两个平台都未提供对应证书配置时，脚本输出跳过警告。设为 `true` 会因缺少凭据而退出失败。已配置证书却缺少一部分凭据、签名错误、时间戳缺失或验证失败也会终止，不应发布此次构建的文件。

脚本会**原地修改两个构建产物**。在隔离的发布环境中使用本次构建的专用副本。不要在带有不受信任代码的流水线里加载签名凭据。临时导入用的环境变量应来自受保护的 CI 密钥，Base64 本身不提供加密。请避免开启变量跟踪或把密钥写入打包路径。失败后重新构建再发布。

## 发布流水线

推送版本标签时，`.github/workflows/release.yml` 在各原生平台构建后、打包和计算文件哈希前运行对应脚本。GitHub Actions 仓库变量 `REQUIRE_PLATFORM_SIGNING=true` 要求两个平台都配置。自定义时间戳地址用仓库变量 `WINDOWS_TIMESTAMP_URL`。所有证书、密码、签名身份与密钥标识均使用下列同名 Secrets。

- Windows 配置 `WINDOWS_SIGN_THUMBPRINT`、`WINDOWS_SIGN_PFX_BASE64` 和 `WINDOWS_SIGN_PFX_PASSWORD`。
- macOS 配置 `MACOS_SIGN_IDENTITY`、`MACOS_SIGN_P12_BASE64`、`MACOS_SIGN_P12_PASSWORD`、`MACOS_NOTARY_KEY_BASE64`、`MACOS_NOTARY_KEY_ID` 和 `MACOS_NOTARY_ISSUER_ID`。

本地命令也支持预配置证书。打包脚本 `make cli-package` 只生成本地开发包，不会访问凭据或发起公证。旧示例工作流 `signing.yml` 不参与标签发布。

## macOS

本机 Apple 芯片调试可用 `make dmg-darwin`。它会构建 ARM64 应用并生成带 Applications 快捷方式的 DMG。正式发布工作流会为两种 Mac 架构各生成 DMG 和自动更新 ZIP。配置签名后先签名并公证应用与 CLI，再制作 DMG 并签名、公证和装订票据。设置 `REQUIRE_PLATFORM_SIGNING=true` 可在缺少平台凭据时阻止发布。

使用装有 Xcode 命令行工具及 `notarytool`、`stapler` 的 macOS 主机。使用 [Apple Developer ID Application 证书](https://developer.apple.com/documentation/security/resolving-common-notarization-issues) 和带时间戳的 Hardened Runtime 签名。

```sh
export REQUIRE_PLATFORM_SIGNING=true
export MACOS_SIGN_IDENTITY='Developer ID Application: Example Company (TEAMID)'
export MACOS_NOTARY_PROFILE='release-notary'
bash scripts/sign-release-macos.sh build/bin/data-recovery.app build/bin/data-recovery-cli build/bin/DataRecovery-local.dmg
```

| 配置项 | 说明 |
|---|---|
| `MACOS_SIGN_IDENTITY` | 钥匙串中的完整身份名，或期望的 40 位证书 SHA-1 指纹 |
| `MACOS_SIGN_KEYCHAIN` | 可选的现有签名钥匙串路径，省略时按系统默认查找 |
| `MACOS_SIGN_P12_BASE64`、`MACOS_SIGN_P12_PASSWORD` | 临时签名证书及密码，需成对配置。与现有签名钥匙串路径二选一 |
| `MACOS_NOTARY_PROFILE` | 已保存的公证凭据名称，可另给 `MACOS_NOTARY_KEYCHAIN` |
| `MACOS_NOTARY_KEY_FILE` 或 `MACOS_NOTARY_KEY_BASE64` | 使用 App Store Connect 团队 API 密钥时提供一项，同时配置 `MACOS_NOTARY_KEY_ID`、`MACOS_NOTARY_ISSUER_ID`。与 profile 二选一 |

临时 P12 导入使用专用钥匙串，退出时清理。公证阶段会将**签名后的应用及 CLI 副本上传给 Apple**。只在有发布授权时运行。脚本等待结果，只接受 `Accepted`，随后给应用附加票据并执行 `stapler validate`、`codesign --verify`、`spctl --assess`。应用与独立 CLI 都位于公证提交包中。独立命令行二进制无法直接附加票据，初次 Gatekeeper 检查可能需要联网。若新增动态库或嵌套帮助程序，应在签署外层应用之前分别签署，深度校验会检查这些组件。

## Windows

在装有 Windows SDK 的受信任 Windows 主机上使用 PowerShell 7。签名工具从本机 SDK 的 x64 目录按版本查找，也可用 `WINDOWS_SIGNTOOL` 指定绝对路径。脚本会校验工具自身的 Microsoft 签名。

```powershell
$env:REQUIRE_PLATFORM_SIGNING = 'true'
$env:WINDOWS_SIGN_THUMBPRINT = '<40 位期望证书指纹>'
pwsh -NoProfile -File scripts/sign-release-windows.ps1 -Desktop build\bin\DataRecovery.exe -Cli data-recovery-cli.exe
```

- `WINDOWS_SIGN_THUMBPRINT` 选择 `CurrentUser\My` 下附带有效私钥的代码签名证书。优先使用预配置的签名节点或兼容的硬件密钥服务。SHA-1 仅用于选择证书。文件签名及时间戳摘要均使用 SHA-256。
- 有可导出的 PFX 时，可同时配置 `WINDOWS_SIGN_PFX_BASE64` 与 `WINDOWS_SIGN_PFX_PASSWORD`。脚本校验证书指纹，只临时导入叶证书，结束时移除本次导入的证书及私钥。如果该指纹已存在，脚本拒绝覆盖。使用预置证书时不传这两个变量。确保证书链已配置。
- 时间戳默认使用 [DigiCert 公布的 RFC 3161 服务](https://knowledge.digicert.com/general-information/rfc3161-compliant-time-stamp-authority-server)。自定义 `WINDOWS_TIMESTAMP_URL` 需使用可信 HTTPS 服务，不要把凭据或查询参数嵌入 URL。签名工具向时间戳服务发出请求。
- 桌面端和 CLI 都须通过 [SignTool](https://learn.microsoft.com/en-us/windows/desktop/SecCrypto/signtool) 的 Authenticode 验证，以及 PowerShell 的签名者指纹、时间戳证书检查。有效签名不保证 SmartScreen 不提示。

## 发布前核对

1. 在两台目标系统分别检查签名，核对证书指纹和时间戳。确认 Apple 回执编号和公证状态。
2. 仅打包验证通过的产物。解压后再次校验，尤其注意 macOS 桌面包的文件权限与资源。
3. CI 发生强制中止时清理逻辑可能来不及运行，应销毁临时节点或核查残留凭据。平台签名不涉及用户磁盘、扫描数据或客户检测报告。

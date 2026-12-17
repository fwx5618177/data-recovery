# 数据恢复大师

开源、跨平台、支持离线工作的数据恢复工具。专为"电脑被盗 / 系统被重置 / 误删 / 误格式化 / BitLocker 锁住 / RAID 崩盘"等真实场景设计。

[![Release](https://img.shields.io/github/v/release/fwx5618177/data-recovery)](https://github.com/fwx5618177/data-recovery/releases)
[![License](https://img.shields.io/badge/license-AGPL--3.0-blue.svg)](#license)
[![staticcheck](https://img.shields.io/badge/staticcheck-0%20warnings-green)]()
[![gosec](https://img.shields.io/badge/gosec-0%20issues-green)]()

[文档目录](docs/README.md) · [文件恢复](docs/recovery/CLI-RECOVERY.md) · [扫盘与定级](docs/diagnostics/DISK-SURFACE.md) · [存储助手](docs/storage/WISH.md) · [升级手册](docs/updates/UPDATES.md)

<p align="center">
  <img src="./assets/screenshots/01-home-light.png" alt="数据恢复大师 v2.9.0 主界面" width="100%" />
</p>

## 存储助手

首页选择 **存储助手**，输入“我的 D 盘误删了几份去年创建的年报”，先预览检索条件，再选来源、核对候选、指定独立输出目录。也可[复核同名候选的正文](docs/recovery/CONTENT-SEARCH.md)、连续观测容量变化、结合 eBay 美、英、澳、加四站或本地报价按实测增长比较扩容选择，或预览冷文件并加密分片。支持可选冗余、WebDAV 与 AWS S3 混合发布、密文取回和桌面还原。默认使用本地规则，可选本机 Ollama 或通过 MCP 对接 AI 客户端。

```sh
data-recovery-cli wish plan --text '我的D盘误删了几份去年创建的年报'
```

参阅 [CLI 和 MCP 接入说明](docs/storage/WISH.md)、[AI 操作技能](.agents/skills/storage-wish/SKILL.md)、[加密归档与还原](docs/storage/STORAGE-ARCHIVE.md)、[三云发布](docs/storage/CLOUD-PUBLISH.md) 和 [Windows 指定窗口截图](docs/diagnostics/DISK-CAPTURE.md)。

[桌面功能与 CLI 对照](docs/reference/CLI-COVERAGE.md)列出了每个桌面后端方法的命令或保留原因。运行 `data-recovery-cli capabilities` 查看当前版本的机器可读清单。`files` 用于扫描报告分页、文件预览、取证导出和失败重试。`local` 用于本机设备、阵列、备份、OCR、共享目录及并行文件扫描。

## 批量硬盘检测

在桌面端选择 **扫盘与定级**，添加指定设备或镜像，设置快速、完整、随机或深度读测。可暂停、继续、按盘续扫，查看响应时间地图、速度、异常偏移、SMART 和分级依据。批次自动生成汇总，镜像或证据不足时保留 UNKNOWN。

用 `make cli` 构建命令行工具。运行 `build/bin/data-recovery-cli surface --output ./batch-01 --pdf ./a.img ./b.img`，可按盘保存读取覆盖率、延迟分布、速度、异常位置和报告。实体设备会尝试采集读测前后的 SMART。已有结果可用 `surface-report` 离线重建报告。

Windows 在 **扫盘与定级 → 连续截图并生成报告** 中选择 HD Tune 或 Victoria 的进程。可导入已有日志，或等待指定的新日志导出。可勾选“日志就绪后拍最后一张”。选择特定版本的 HD Tune Pro 时，另有实验性 `surface-hdtune` 命令，核对设备序号、序列号和审批后可启动只读错误扫描。Victoria 仍需在软件中选盘启动。保留原件、回执和报告，按[采集说明](docs/diagnostics/DISK-CAPTURE.md)联合校验。

AI 可通过本地 CLI 或 stdio MCP 启动后台任务、查询状态和离线出报告。可在中断后整批续扫，导入 HD Tune / Victoria 的历史记录，并通过人工标注样本检查定级规则。可独立[核验原生逐块记录和报告](docs/diagnostics/NATIVE-AUDIT.md)。参阅 [第三方导入](docs/diagnostics/DISK-IMPORT.md)、[批次检测与 MCP](docs/diagnostics/DISK-SURFACE.md)、[文件恢复 CLI](docs/recovery/CLI-RECOVERY.md) 和 [AI 扫盘技能](.agents/skills/disk-surface/SKILL.md)。

## 界面展示

支持 **暗黑 / 明亮 / 专业 / 跟随系统** 四套主题、中英文切换与 `Cmd/Ctrl + K` 全局命令速查，覆盖本机磁盘、RAID、加密卷、NAS 与移动端全链路恢复：

| 扫描与恢复工作台（NTFS + 深度雕刻 / 置信度评估） | 取证工具矩阵（暗黑主题） |
| :---: | :---: |
| <img src="./assets/screenshots/02-workbench.png" alt="扫描与恢复工作台" width="100%" /> | <img src="./assets/screenshots/03-forensics-dark.png" alt="取证工具暗黑主题" width="100%" /> |

| 加密卷解锁扫描（VeraCrypt / LUKS / FileVault） | RAID 探测与只读虚拟重组（含降级缺盘重建） |
| :---: | :---: |
| <img src="./assets/screenshots/04-encrypted-unlock.png" alt="加密卷解锁扫描" width="100%" /> | <img src="./assets/screenshots/05-raid-assemble.png" alt="RAID 探测与虚拟重组" width="100%" /> |

<details>
<summary><b>更多界面：局域网 NAS 自动发现（mDNS）与 SMB / NFS 共享枚举</b></summary>
<br />
<p align="center">
  <img src="./assets/screenshots/06-nas-discovery.png" alt="NAS 局域网自动发现与共享枚举" width="90%" />
</p>
</details>

---

## 下载安装

从 [Releases 页面](https://github.com/fwx5618177/data-recovery/releases) 选择带版本号的 Windows、macOS 或 Linux 发行包。按 [签名说明](docs/updates/SIGNING.md) 使用独立确认的发行公钥，先验证签名，再核对下载文件摘要。

```bash
openssl pkeyutl -verify -pubin -inkey release_pubkey.pem \
  -rawin -in SHA256SUMS.txt -sigfile SHA256SUMS.txt.sig
sha256sum --check --ignore-missing SHA256SUMS.txt
```

macOS 首次安装请选择与芯片匹配的 DMG，Apple 芯片用 `mac-arm64.dmg`，Intel 用 `mac-amd64.dmg`。打开后将应用拖到 Applications（应用程序），推出磁盘映像，再从“应用程序”打开。只有 ZIP 的旧版本请先解压，再用访达移动整个应用。不要从挂载的 DMG 中长期运行。

默认以普通用户权限启动。扫描物理盘需要额外权限，可在首页按需提权。首次迁移请阅读[更新手册](docs/updates/UPDATES.md)。

---

## 支持的设备

| 设备类型 | 连接方式 | 推荐度 |
|---|---|---|
| **机械硬盘 HDD** | SATA / USB 硬盘盒 | ⭐⭐⭐⭐⭐ 最推荐 |
| **笔记本拆出的硬盘** | 硬盘盒外接 | ⭐⭐⭐⭐⭐ 被盗场景 |
| **SSD** | 同上 | ⭐⭐⭐ TRIM 前能恢复，TRIM 后物理归零 |
| **U 盘 / SD 卡 / 相机卡** | 直接插 USB | ⭐⭐⭐⭐ |
| **Android 手机存储** | 通过读卡器读内置 eMMC / UFS 镜像 | ⭐⭐⭐ F2FS 基础枚举 |
| **NAS 硬盘** | 拆出后硬盘盒 | ⭐⭐⭐⭐ 支持 RAID 重组 |
| **磁盘镜像文件** | `.img` / `.dd` / `.raw` / `.vhd` / `.vhdx` | ⭐⭐⭐⭐⭐ **最安全** |
| **VSS 卷影副本** | 直接扫 Windows 系统快照 | ⭐⭐⭐⭐ 重装后找回旧文件 |

> **强烈推荐**先用 `ddrescue` / `HDDSuperClone` 把源盘 dump 成镜像，再扫镜像。源盘只读一次，后续所有分析在镜像上做 —— 防写入、能反复试。

---

## 支持的文件系统

| 文件系统 | 识别 | 文件枚举 | 已删除恢复 | 常见场景 |
|---|:-:|:-:|:-:|---|
| **NTFS** | ✅ | ✅ MFT 深度 | ✅ | Windows 系统盘、U 盘、移动硬盘 |
| **FAT12 / FAT16 / FAT32** | ✅ | ✅ | ✅ | 老 U 盘、相机卡、启动盘 |
| **exFAT** | ✅ | ✅ | ✅ | 现代 U 盘 / SD 卡 / Xbox |
| **ext2 / ext3 / ext4** | ✅ | ✅ extent tree | ✅ | Linux 系统 / Android |
| **APFS** | ✅ | ✅ omap + fs B-tree | ✅ | macOS 10.13+ / iOS |
| **HFS+ / HFSX** | ✅ | ✅ Catalog B-tree | ⚠️ 残留 | Time Machine 备份 |
| **Btrfs** | ✅ | ✅ FS-tree + chunk catalog + 路径回溯 | ✅ | openSUSE / Synology NAS |
| **XFS** | ✅ | ✅ inobt + bmbt | ⚠️ | RHEL / CentOS |
| **F2FS** | ✅ | ✅ NAT + inode | ⚠️ | Android / 嵌入式 |
| **ZFS** | ✅ | ✅ dnode + ZAP micro | ⚠️ | TrueNAS / FreeBSD |
| **ReFS** | ✅ | 🔶 启发式提取 | ⚠️ | Windows Server / Win11 Pro |
| **LUKS / LUKS2** | ✅ | ✅ 真解锁后扫（PBKDF2 + Argon2id + AFsplitter + AES-XTS / CBC-ESSIV） | ✅ | Linux 加密盘 |
| **VeraCrypt / TrueCrypt** | ✅ | ✅ 真解锁后扫（PBKDF2-SHA512/256/RIPEMD-160 + AES/Twofish/Serpent + cascade + PIM） | ✅ | 跨平台加密 |

---

## 加密卷解锁

| 加密 | 解锁方式 | 状态 |
|---|---|---|
| **BitLocker** (AES-XTS) | Recovery key (48 位) | ✅ |
| **BitLocker** (AES-XTS) | 用户密码 | ✅ |
| **BitLocker** (AES-XTS) | Startup key (BEK 文件) | ✅ |
| **BitLocker** (AES-XTS) | TPM 卷的内存镜像 VMK 暴力搜 | ✅ 支持 `hiberfil.sys` / winpmem / DumpIt / VMware `.vmem` |
| **BitLocker** (AES-CBC + Elephant Diffuser) | Vista / Win7 老格式 | ✅ |
| **FileVault** (APFS 加密卷) | 用户密码 | ✅ 完整链：keybag → PBKDF2 → AES-KeyWrap → VEK |
| **ZFS native encryption** | 用户密码 | ✅ PBKDF2-SHA512 + AES-KeyWrap + HKDF + AES-GCM |
| **LUKS1 / LUKS2** | 用户密码 | ✅ PBKDF2 + Argon2id KDF + AFsplitter + AES-XTS-plain64 / CBC-ESSIV / CBC-plain；4K sector + sha1/sha512 csum + 跨 keyslot 进度回调 |
| **VeraCrypt / TrueCrypt** | 用户密码 [+ PIM] | ✅ PBKDF2-{SHA-512/256/RIPEMD-160} × {AES-XTS, Twofish-XTS, Serpent-XTS, AES-Twofish/Twofish-Serpent/Serpent-AES cascade, AES-Twofish-Serpent/Serpent-Twofish-AES 3-cipher cascade}；含系统加密 layout (offset 31744) + auto-detect 路径 |

**BitLocker TPM 卷**：自动扫描挂载盘内 `C:\hiberfil.sys` / `C:\Windows\MEMORY.DMP` 等作为候选 memory image。

---

## RAID / 存储池

| 类型 | 支持 | 说明 |
|---|:-:|---|
| **RAID 0** | ✅ | 任意条带宽度 |
| **RAID 1** | ✅ | 镜像 |
| **RAID 5** | ✅ | left-symmetric，单盘缺失 XOR 重建 |
| **RAID 6** | ✅ | GF(2⁸) Reed-Solomon 双盘缺失 |
| **RAID 10** | ✅ | mirror pair × stripe |
| **mdadm 自动检测** | ✅ | 读 v1.x superblock，按 array UUID 跨盘分组 + role 排序 |
| **ZFS RAIDZ1** | ✅ | XOR 重建 |
| **ZFS RAIDZ2** | ✅ | 单缺 / 双 data / P+data / Q+data / 双 parity 全组合 |
| **ZFS RAIDZ3** | ✅ | 3 data 盘同时缺（3×3 Vandermonde GF 求逆） |
| **LVM2** | ⚠️ | 识别，建议原系统 `vgchange -ay` 后挂载再扫 |
| **Windows Storage Spaces** | ⚠️ | 识别，建议在原 Windows 挂载池后再扫 |

---

## 碎片重组 (Carving + Stitching)

大多数工具只能 carve "连续扇区" 的文件。本工具对**碎片化**文件做深度重组：

| 格式 | 算法 | 原理 |
|---|---|---|
| **JPEG** | block-graph stitching + entropy 健康度 | RST marker 序号约束 + 熵流非法 marker 比例检测 |
| **PNG** | chunk CRC32 驱动 | 每 chunk 独立 CRC → 拼接正确性数学可验证 |
| **MP4 / MOV / HEIC** | atom 自述 size 链 | box size 做硬边界 + moov+mdat 双命中验证 |
| **ZIP** | Central Directory 反查 | 从文件尾 EOCD 跳到 CD → 按 entry LocalHeader offset 读取；支持 ZIP64 |
| **PDF** | startxref 偏移验证 + obj 数量兜底 | 解 startxref 值验证 xref 表位置 + 兼容 PDF 1.5+ xref stream |

### 深度雕刻签名库
30+ 文件类型签名：图像、文档、音频、视频、压缩、数据库、邮件、虚拟机、3D 模型、CAD 图纸等。

---

## 压缩算法

| 压缩 | 实现 | 用途 |
|---|---|---|
| **LZNT1** | 纯 Go | NTFS 压缩文件 |
| **LZX** | 纯 Go（780 行） | WIM / Compact OS / Exchange |
| **LZFSE v1 / bvxn (LZVN)** | 纯 Go | macOS decmpfs 默认小文件 |
| **LZFSE v2 / bvx2** | 纯 Go FSE | macOS decmpfs 大文件 |
| **LZ4** | 纯 Go（本地实现） | ZFS 默认压缩 |
| **ZSTD** | klauspost/compress | ZFS / Btrfs 现代压缩 |
| **zlib (deflate)** | 标准库 | HFS+ decmpfs / Btrfs / 通用 |

---

## 恢复取证与独立校验

CLI 的 `evidence` 和 `evidence-verify` 用法见 [取证命令与独立校验](docs/recovery/RECOVERY-EVIDENCE.md)。

桌面端成功写出完整或部分恢复的文件后，会进入“正在生成取证包”阶段。程序仅对本次写出的文件计算摘要。每次导出在恢复输出目录内新建独立的 `evidence-日期-随机标识/` 子目录。可在恢复结果页点击“打开取证目录”。附件写入失败时保留已恢复文件，任务显示失败原因。

| 文件 | 内容 |
|---|---|
| `custody.json`、`custody.plist` | 工具版本、操作员、时间、来源、每个文件的大小和 SHA-256、清单摘要 |
| `custody.signed.json` | 带本机 Ed25519 签名的清单，可附 RFC 3161 响应 |
| `evidence_report.html` | 可在浏览器中打开及打印的取证报告 |
| `evidence.zip` | 已签名清单、签名原文、公钥、签名、校验脚本与说明。原始恢复文件需另外保管 |

- 在桌面端使用“校验证据保管链”，选择含 `custody.json` 的目录。新目录需保留原名和相对于恢复文件的位置，旧版直接放在输出目录的清单也可校验。
- 如需独立校验，在可信环境解压取证包，检查脚本后使用 Bash、Python 3、OpenSSL 3 或更新版本运行 `bash verify.sh`。脚本会检查清单、签名原文、公钥及签名。需通过独立渠道核对公钥指纹。文件本身的 SHA-256 需另行比对。
- 桌面端默认本地签名。若需外部时间戳，启动前将 `DATA_RECOVERY_TSA_URL` 设为指定的 HTTPS 时间戳服务。程序向该服务提交签名原文的 SHA-256 和随机数。若未取得匹配的响应，保留本地签名包并提示失败。
- 若取证包附有时间戳，请使用独立获得的可信根证书运行 `TSA_CA_FILE=/trusted/root.pem bash verify.sh`，需要时再设置 `TSA_CHAIN_FILE` 指定中间证书。原始响应的签名、证书链和摘要由 OpenSSL 核实，以验证通过的响应内时间为准。

---

## 文件完整性校验

恢复前 validator 检测碎片化文件，避免"半截图打开失败":

- **JPEG**：扫 SOS 之后到 EOI 之间的熵流非法 marker 比例（检出 NTFS 碎片 extent）
- **PNG**：chunk CRC 验证
- **PDF**：startxref 偏移在文件内 + 指向有效 xref / xref stream
- **MP4**：moov + mdat 必须双命中 + box 链完整遍历

低健康度文件自动分到 `_low_confidence/` 子目录，不冒充"成功"。

---

## 自动更新与灰度发布

桌面端在「关于」中管理更新，可选择稳定版、测试版或金丝雀版。默认在后台下载，下一次启动前重新核对签名渠道和撤回状态。可以改成仅通知、只下载、空闲安装或关闭。CLI 默认关闭，通过 `data-recovery-cli update --help` 查看独立的自升级命令。

**从 v2.10.0 或更早版本迁移，需要先手动安装一次新版。** 旧的待安装记录不会执行。新安装器按系统、架构和产品选择已签名包，支持断点续传、差分、整包回退和启动异常自动还原。设置环境变量 `DATA_RECOVERY_NO_AUTO_UPDATE=1` 可禁用自动更新与结果上报。

参阅[升级与迁移手册](docs/updates/UPDATES.md)、[发布签名](docs/updates/SIGNING.md)、[动态灰度和故障回退](docs/updates/UPDATER-CONTROL.md)。

---

## 典型使用场景

### 1. 电脑被盗 / 被重置

1. 拆硬盘 → 用硬盘盒外接到另一台电脑（**不要**把盘装回或格式化）
2. 用 `ddrescue` 整盘 dump 到大容量目标盘：
   ```bash
   ddrescue --no-scrape /dev/sdX /path/to/image.img /path/to/map.log
   ```
3. 启动本工具 → 选镜像文件 → 完整扫描
4. BitLocker 自动检测 → 填 recovery key 或 hiberfil.sys 路径
5. 选文件恢复到**另一块物理盘**（同盘保护自动阻止）
6. 在恢复结果页打开取证目录，核对清单和签名

### 2. U 盘误删或误格式化

仅误删时，可从「外部设备」进入「U 盘 / SD 卡 / 移动硬盘」。已识别的 FAT、exFAT、NTFS 逻辑卷默认选中「快速」，先查目录与删除记录。保留的目录记录不足时，改选「完整」。深扫时总进度按各阶段加权，深扫已读比例按实际读取量计算，时间估算针对深扫阶段。

误格式化时请直接使用完整扫描。

1. 插 U 盘，**不要**写任何东西
2. 启动工具 → 选 U 盘 → 完整扫描（含 NTFS MFT + FAT dir + 深度 carver + 签名识别）
3. `_low_confidence/` 子目录放可能碎片化文件，建议手动打开确认

### 3. NAS 硬盘 RAID 恢复

1. 把 NAS 所有硬盘同时接到一台 Linux / 带多 SATA 口的机器
2. 本工具 → "RAID 自动检测" → 选所有盘 → 自动识别 mdadm / ZFS 阵列
3. 组装后虚拟盘 → 常规扫描

### 4. 系统重装后找回老文件

1. 管理员 CMD / PowerShell → `vssadmin list shadows`
2. 本工具启动时自动列出所有 VSS 快照
3. 选重装前的快照 → 扫描 → 恢复

---

## 质量保证

```
Go 包数量：30+  |  代码行数：~40,000
静态分析（staticcheck / gosec）：0 警告
并发安全（go test -race -count=10 核心包）：0 DATA RACE
Fuzz 覆盖（NTFS / APFS / carver / Btrfs parser）：2500 万次执行
Fuzz + 组件 round-trip 抓到的真 bug：13 个（全部已修 + 加回归测试）
跨平台交叉编译：Windows amd64/arm64 / Linux amd64 / macOS arm64
CI：staticcheck + gosec + race test 每 PR 跑
```

---

## 对比业内工具

本工具不取代专业商业工具（R-Studio 有 20 年真实案例积累，开源工具很难追平）。**定位差异化**：

| 维度 | 本工具 | PhotoRec | R-Studio | EaseUS |
|---|:-:|:-:|:-:|:-:|
| 开源可审计 | ✅ | ✅ | ❌ | ❌ |
| 取证证据链（签名+时间戳） | ✅ | ❌ | ❌ | ❌ |
| BitLocker 解锁 | ✅ 全套 | ❌ | ✅ 全套 | 🟡 部分 |
| ZFS 完整栈（LZ4/ZSTD/加密/RAIDZ） | ✅ | ❌ | ❌ | ❌ |
| 碎片重组 | 🔶 基础 | ❌ | ✅ 业界第一 | ✅ |
| 真实案例沉淀 | ❌ 新项目 | ✅ 20 年 | ✅ 20 年 | ✅ 10 年 |

**用法建议**：关键数据用 PhotoRec + R-Studio Demo + 本工具**交叉验证**，三者结果对比。

---

## 物理上做不到的事

| 场景 | 为什么 |
|---|---|
| SSD 完全 TRIM 后 | 控制器物理归零，数据在硬件层消失 |
| 整盘写零 / 安全擦除 | 旧数据被真实覆盖 |
| 没 recovery key 且无原机内存 | TPM 密钥在原机硬件里，跨平台无法获取 |
| 磁头损坏 / 物理坏道 | 必须先用 ddrescue 抢救，本工具吃镜像 |

---

## 从源码构建

```bash
# 需要 Go 1.25+ / Node 20+ / pnpm 10.33.2 / Wails v2.12.0
go install github.com/wailsapp/wails/v2/cmd/wails@v2.12.0
cd frontend && pnpm install --frozen-lockfile && cd ..

# 开发模式（热重载）
wails dev

# 发布构建
wails build -platform windows/amd64
wails build -platform linux/amd64

# 检查 Go 子包、短模式竞态、前端类型和测试、格式及生产构建
make check

# 补充回归用例与平台构建
make test-review
make verify-platforms
staticcheck ./...
golangci-lint run ./...
```

---

## 隐私保证

- 🔒 **本地优先**。默认离线分析。检查更新、显式调用 eBay 查询、用户批准的云端发布与取回会联网。可选 Ollama 使用本机回环地址，外部模型客户端与同步工具的联网行为由各自配置决定。
- 🔒 **密钥不落盘**：BitLocker key / FileVault key / 内存 VMK 只在内存使用
- 🔒 **只读源盘**：扫描全程源盘只读
- 🔒 **同盘保护**：输出目录必须不同物理盘（Windows IOCTL 真实校验）
- 🔒 **无遥测**：不收集任何使用数据
- 🔒 **诊断包透明**：只含日志 + session，导出前可自行审查

---

## 文档

按任务查找操作步骤，请从[文档目录](docs/README.md)开始。查阅各版本变更，请看[版本历史](CHANGELOG.md)。

新增专题文档时，请放入对应的 `docs/` 子目录，在目录页添加入口，并同步更新 [CLI 离线资料清单](scripts/disk-cli-files.txt)。本地扫描报告和内部资料不随项目发布。

---

## License

AGPL-3.0 — 确保所有修改版本保持开源，B2B 友好。

## 致谢

参考开源项目：sleuthkit / dislocker / libfsapfs / btrfs-progs / openzfs / klauspost/compress

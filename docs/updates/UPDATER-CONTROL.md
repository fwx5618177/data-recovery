# 更新灰度控制服务

`cmd/update-control` 是独立的 Go 程序。管理员在部署主机上运行命令，服务通过 HTTP 下发签名清单并接收用户自愿发送的结果。没有 HTTP 管理接口。三个渠道 `stable`、`beta`、`canary` 分别维护发布版本、灰度比例、撤销名单和回退目标。客户端直接从签名清单指定的 HTTPS 地址下载软件包。

## 准备密钥与服务

下面示例在 Linux 或 macOS 的受限服务账号下运行，使用项目已有的纯 Go SQLite 驱动。先准备离线发布公钥 `release.pub`、CI 生成的原始清单及对应签名。离线发布私钥只交给发布流程。在线控制服务使用独立的 Ed25519 密钥，不能用发布密钥代替。

```sh
go build -o ./update-control ./cmd/update-control
umask 077
mkdir control-secrets
./update-control keygen --out control-secrets/control.key --pub control.pub
./update-control init --state control-data --release-pub release.pub --control-pub control.pub
./update-control serve --state control-data --key control-secrets/control.key
```

- `keygen` 独占创建文件，只将公钥输出到标准输出。公钥文件可用原始 32 字节、标准 Base64 或 PKIX PEM。私钥文件支持 32 字节种子的标准 Base64 或未加密的 PKCS#8 PEM。Unix 私钥文件和状态目录不可向组或其他用户开放，路径不能经过符号链接。生成密钥时其父目录也必须私有。
- 也可通过服务管理器注入 `DR_CONTROL_KEY` 并省略 `--key`。两者互斥。Windows 请使用环境密钥，另在受限主机生成密钥，通过 ACL 限制状态目录。不要把私钥放进命令参数、日志、代码库或客户端。建议将控制数据与私钥置于本机专用目录，限定服务账号和授权管理员访问。
- `init` 要求全新目录，保存两个不同的公钥，不存私钥。其他命令每次都要指定同一 `--state`。服务默认监听 `127.0.0.1:8787`，只接受数字回环地址。远程部署由同机反向代理终止 HTTPS，关闭访问日志和缓存，不记录请求体、票据或转发地址。
- 构建客户端时通过 Go 链接参数 `-X data-recovery/internal/updater.ControlURL=https://updates.example.org`、`-X data-recovery/internal/updater.ControlPublicKey=控制公钥Base64`、`-X data-recovery/internal/updater.EmbeddedPublicKey=发布公钥Base64` 固定服务和两个公钥。用实际地址和密钥替换示例值。本机测试可指定 `http://127.0.0.1:8787`。

## 导入与管理

在另一终端进入相同工作目录。下面以已签名的稳定版为例。签名覆盖 JSON 原字节，支持 64 字节原始签名或标准 Base64。重新排版 JSON 也会使签名失效。

```sh
./update-control publish --state control-data --channel stable \
  --release update-stable.json --signature update-stable.json.sig --rollout 1
./update-control status --state control-data --channel stable
curl -i http://127.0.0.1:8787/v1/manifest/stable
```

导入会核对签名、渠道、有效期、包地址和摘要格式，拒绝暂停、已撤销、嵌套封装、重复版本或倒退的发布清单。同渠道新发布的版本和离线序号都必须严格递增。线上序号取离线序号与上一线上序号加一的较大值，回退也会增大线上序号。在线签名的有效期最长 24 小时，不能超过离线清单有效期。每次请求都重新验证原文，签名失效或过期会停止下发。在线封装总大小限制为 1 MiB。

每次变更前先用 `status` 复核当前版本及 `sequence`。下例假设首次导入的序号为 501，实际操作请使用上一条命令返回的序号。并发变更会使旧序号被拒绝。

```sh
./update-control pause --state control-data --channel stable --expect 501
./update-control resume --state control-data --channel stable --expect 502
./update-control rollout --state control-data --channel stable --expect 503 --rollout 100
./update-control mark-good --state control-data --channel stable --expect 504
```

`pause` 暂停下发资格，可恢复。比例为 0 仍允许白名单或最低版本规则命中的客户端，完全暂停请用 `pause`。`mark-good` 只接受活动中的 100% 版本，表示管理员已经独立验证该版本可作为下一次回退的目标。管理员应先核实目标覆盖全部系统和架构，监控原始签名的剩余有效期。控制面不会主动下载或运行安装包。

新版本可从小比例开始自动推进。下例假设新发布的离线序号为 506，尚未发生新的自动决策。

```sh
./update-control publish --state control-data --channel stable \
  --release next/update-stable.json --signature next/update-stable.json.sig \
  --rollout 1 --step 10 --minutes 60 --samples 100 \
  --promote-below 2 --stop-at 10 --critical 5 --auto-rollback
./update-control status --state control-data --channel stable
```

遇到问题时可以选择下列一种处置。

```sh
./update-control withdraw --state control-data --channel stable --expect 506
# 或直接回退至本渠道已验证的版本
./update-control rollback --state control-data --channel stable --expect 506
```

`withdraw` 将当前版本加入撤销名单并暂停，无法通过 `resume` 重新启用。若已先执行撤回，再回退须使用撤回后的新序号。`rollback` 要求不同的、有效且未撤销的同渠道已验证版本，使用其原始包清单、原有分组和 100% 比例，把故障版本加入撤销名单。实际恢复取决于客户端联网、设置、平台包覆盖和本地安装检查。不能据此推断所有已安装客户端都已完成降级。

## 指定分组与最低版本

`target` 一次性替换当前版本的三项规则，空字符串和空数组表示清除。输入是严格 JSON，拒绝缺字段、额外字段、重复或冲突的 ID。允许和拒绝两组共最多 2048 个 ID，每个是客户端生成的 64 位小写十六进制随机值。名单会随公开清单下发，只应使用获授权公开的随机分组 ID。不要使用设备序列号、姓名、邮箱或业务文件名。

```json
{"minimumVersion":"v1.2.0","allow":[],"deny":[]}
```

将配置保存为 `rules.json` 后，按当前序号执行。

```sh
./update-control target --state control-data --channel stable --expect 506 --rules rules.json
```

规则只属于当前渠道和版本。拒绝名单优先，允许名单可越过普通灰度比例。低于最低版本、或当前版本被撤销的客户端可能收到强制更新建议。暂停优先于上述规则。

## 指标与自动决策

`status` 报告当前版本、比例、序号、策略、清单是否可签发、是否存在有效回退目标、当前阶段总计与分产品结果，以及最近 50 个历史阶段。结果包括 `installed`、`failed`、`rolled_back`、`crashed`、`download_failed`。失败率是所有非成功终态数除以收到的终态总数。无样本时显示 0，判断时必须同时查看 `reports`。这些是自愿上报的结果，不能用作安装总量或全量故障率。

| 参数 | 默认值 | 含义 |
| --- | --- | --- |
| `--rollout` | 1 | 初始百分比，范围 0 至 100 |
| `--step` | 0 | 每次增加的百分点，0 关闭自动扩量 |
| `--minutes` | 60 | 每阶段最短观察时间 |
| `--samples` | 100 | 每个产品的最低样本数，至少 20 |
| `--promote-below` | 2 | 总体和各产品失败率均严格低于这个百分比才可扩量 |
| `--stop-at` | 10 | 总体或单个产品达到样本量且失败率达到这个百分比就熔断 |
| `--critical` | 5 | 崩溃与回退事件合计达到此数立即熔断，至少 3 |
| `--auto-rollback` | 关闭 | 熔断时优先回到有效的已验证版本，否则撤回并暂停 |

新事件到达时立即评估，服务还会每分钟评估一次。自动扩量只适用于 1 至 99% 的活动阶段。缺少任何产品的样本时保持原比例。每次策略变更新建阶段并重新计数，迟到事件回填原阶段，可以触发同版本的熔断，不能帮助新阶段扩量。恢复数据库时不要使用落后于客户端已接收序号的备份，否则客户端会拒绝旧策略。

## 接口和隐私限制

- `GET /v1/manifest/{channel}` 返回 JSON，`X-Update-Signature` 是原始响应正文的 Ed25519 标准 Base64 签名。正文含离线 `release` 与 `releaseSignature`。未暂停时还返回不透明的一次性 `X-Update-Ticket`。不需要安装标识、文件路径或设备信息。
- 客户端选择参与后，将 `id, channel, version, sequence, status, product, ticket` 七个字段以 JSON 发到 `POST /v1/events`。ID 是 16 字节随机数的 32 位小写十六进制表示。产品取 `desktop` 或 `cli`。每票仅限一次终态，绑定渠道、版本、序号和到期时间。成功与幂等重试返回 204，票据伪造返回 403，有效但过期返回 410，超长请求返回 413，限流返回 429。
- 请求体最多 2 KiB。每分钟最多处理 1200 个请求，同一直接来源最多 120 个。服务不信任转发地址头。反向代理会共用同一来源限额，应在入口另做限流并评估容量。匿名票据无法证明独立设备数量，也无法阻止主动申请大量有效票据的攻击。自动策略只适合受控部署，公开入口应先观察样本并保留人工复核。
- 事件不保存原文、IP、客户端 ID 或自由文本。内存中的来源计数按分钟更换密钥化摘要。数据库只保留结果计数、策略及短期去重摘要，过期摘要在新事件到达或每分钟轮询时清理。停机期间不会自动清理。所有管理变更、事件计数、去重、阶段迁移均在 SQLite 事务中完成。

运行 `go test -race ./internal/updatecontrol ./cmd/update-control` 可验证临时密钥、本机模拟服务、真实客户端读取、授权策略、并发重试和回退。测试不发布软件或执行安装。

## Linux 部署样例

### 先做隔离自检

在项目根目录运行。自检脚本需要 Python 3.9+ 和支持 Ed25519 的 OpenSSL 3+，服务本身无需 Python 或 OpenSSL 命令行工具。

```sh
go build -o ./update-control ./cmd/update-control
python3 deploy/update-control/smoke.py --binary ./update-control
```

[自检脚本](../../deploy/update-control/smoke.py) 在临时目录生成两对测试密钥，导入合成清单，在随机回环端口启动编译后的服务。它会独立验签，检查重试去重、暂停、禁止远程发布和正常关机。预期最后一行以 `PASS` 开头。整个过程不会下载软件包，也不会使用生产密钥或管理系统服务。

### 准备专用服务账号

下面命令适用于使用 systemd 252 或更高版本的 Debian 系统。需要已核对来源的 Linux 服务二进制、离线发布公钥 `release.pub` 和配套的 CI 签名产物。请在新部署的主机上执行一次。若已使用前面的本机演示流程，生产环境应使用独立的状态库和密钥。

```sh
set -eu
sudo useradd --system --user-group --home-dir /var/lib/dr-update --no-create-home \
  --shell /usr/sbin/nologin dr-update
sudo install -o root -g root -m 0755 ./update-control /usr/local/bin/update-control
sudo install -d -o root -g dr-update -m 0750 /etc/dr-update
sudo install -d -o root -g root -m 0700 /etc/dr-update/private
sudo install -d -o dr-update -g dr-update -m 0700 /var/lib/dr-update
sudo install -o root -g dr-update -m 0640 release.pub /etc/dr-update/release.pub
sudo /usr/local/bin/update-control keygen \
  --out /etc/dr-update/private/control.key --pub /etc/dr-update/control.pub
sudo chgrp dr-update /etc/dr-update/control.pub
sudo chmod 0640 /etc/dr-update/control.pub
sudo -u dr-update /usr/local/bin/update-control init --state /var/lib/dr-update/store \
  --release-pub /etc/dr-update/release.pub --control-pub /etc/dr-update/control.pub
```

记录 `keygen` 输出的公钥，给客户端构建流程配置 `ControlPublicKey`。生产主机只需要离线发布公钥。线上签名私钥由 root 保管，[服务单元](../../deploy/update-control/dr-update-control.service) 通过 [systemd 凭据机制](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#LoadCredential=) 将其只读副本提供给服务。请勿把发布私钥放到服务端，也不要在普通管理命令中传入在线密钥。

### 导入首个版本并启动

在已核验的 CI 产物目录中执行前两条命令。通过固定的导入目录提供只读产物，避免将操作员主目录的读取权限授予服务账号。后续发布也可采用同样方式，只需使用新的版本和离线序号。运行服务单元相关命令前回到仓库根目录。

```sh
sudo install -o root -g dr-update -m 0640 update-stable.json update-stable.json.sig /etc/dr-update/
sudo -u dr-update /usr/local/bin/update-control publish --state /var/lib/dr-update/store \
  --channel stable --release /etc/dr-update/update-stable.json \
  --signature /etc/dr-update/update-stable.json.sig --rollout 1

sudo install -o root -g root -m 0644 deploy/update-control/dr-update-control.service \
  /etc/systemd/system/dr-update-control.service
sudo systemd-analyze verify /etc/systemd/system/dr-update-control.service
sudo systemctl daemon-reload
sudo systemctl enable --now dr-update-control.service
sudo systemctl is-active dr-update-control.service
sudo systemctl show dr-update-control.service -p User -p Group -p StateDirectory
sudo -u dr-update /usr/local/bin/update-control status --state /var/lib/dr-update/store --channel stable
curl --noproxy '*' -fsS --max-time 10 -o /dev/null -w '%{http_code}\n' \
  http://127.0.0.1:8787/v1/manifest/stable
```

检查服务状态为 `active`，用户和组均为 `dr-update`，`status` 的 `serving` 为真，回环请求返回 200。后续管理命令均以 `sudo -u dr-update /usr/local/bin/update-control` 运行，使用 `--state /var/lib/dr-update/store`。状态目录由 systemd 持久保留。更换主机前请先停服，备份整份状态目录和在线密钥并分开保管，恢复时保持权限与原有发布序号。

### HTTPS 入口和验收

使用已有域名与有效证书。将 [Nginx 模板](../../deploy/update-control/nginx.conf) 中所有 `updates.example.org` 换成实际域名，调整证书路径后另存为 `dr-update.conf`。模板必须由 `http {}` 上下文引入一次。为更新服务使用独立的 HTTPS 入口，核实其他默认站点、上游负载均衡和 CDN 不会缓存响应或记录客户端请求、地址、票据。以下命令假设网关已安装并启用 Nginx，且主配置会加载 `/etc/nginx/conf.d/*.conf`。

```sh
sudo install -o root -g root -m 0644 ./dr-update.conf /etc/nginx/conf.d/dr-update.conf
sudo nginx -t && sudo systemctl reload nginx
BASE=https://updates.example.org
curl -fsS --max-time 12 -o /dev/null -w '%{http_code}\n' "$BASE/v1/manifest/stable"
curl -sS --max-time 12 -o /dev/null -w '%{http_code}\n' "$BASE/v1/publish"
curl -sS --max-time 12 -o /dev/null -w '%{http_code}\n' "$BASE/v1/events"
```

替换 `BASE` 后，三次请求依次应返回 200、404、405。不要用 `-k` 跳过 TLS 校验。再使用已固定双公钥和服务地址的测试客户端执行 `data-recovery-cli update check`，核对渠道、序号、版本和比例。未进入灰度的设备也应能完成清单校验。生产验收不要发送模拟安装结果。

模板使用 [Nginx 请求限流](https://nginx.org/en/docs/http/ngx_http_limit_req_module.html)，每个来源的查询和上报速率分别为每分钟 12 和 4，整个站点每分钟 75，允许少量突发，超限返回 429。模板关闭请求访问日志、代理缓存和响应落盘缓冲，限制事件体为 2 KiB，依据 [代理请求头配置](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_pass_request_headers) 只透传必要的请求头。所有反代流量共用后端的每来源 120 次每分钟限额。部署前请按此限制评估真实规模，避免将大批客户端安排在同一分钟检查。

若请求返回 503，先用 `status` 检查离线清单有效期和签名，再通过 `sudo journalctl -u dr-update-control.service -n 30 --no-pager` 检查启动或策略计算错误。配置校验失败请先更正模板并重测，不要开放 8787 端口或放宽密钥权限。

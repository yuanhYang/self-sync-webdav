# self-sync-webdav · Zotero 自建 WebDAV 附件同步服务

> **仅限非商业使用，禁止闭源分发和闭源托管。** 分发软件或向他人提供网络服务时，须向接收者或用户免费提供实际版本的完整源码，修改版沿用相同许可。详见[非商业源码共享许可协议](LICENSE)。

面向个人与小团队（200 GB 级存储）的自建 Zotero WebDAV 附件同步与管理服务。采用「Zotero 官方免费元数据同步（Data Sync）+ 自建 WebDAV 附件同步（File Sync）+ 独立管理后台」架构。适用边界：Zotero 原生 WebDAV 仅适用于**个人文献库（My Library）**，不支持群组库（Group Libraries），网页端文献库（Web Library）也不会通过 WebDAV 读取附件。

**功能范围**　内置 WebDAV 附件同步、账号与配额管理、邮件注册与密码找回、同步日志、维护模式和在线备份。请在 Zotero 客户端中阅读附件。

| 待验收场景 | 需要补齐的记录 |
| --- | --- |
| 真机跨设备同步 | 桌面、iOS、Android 客户端版本，以及至少 50 MB 附件跨端下载后的 SHA-256 |
| 50 MB 配额子账号 | 网页开户、签发 DAV 密码、真机同步、超额返回 507、后台用量与日志对应 |
| 生产备份恢复 | 盘外加密备份在空卷恢复后，账号可登录、附件可下载且哈希一致 |

## 文档导航

| 要做的事 | 从这里开始 |
| --- | --- |
| 在云服务器上部署 | [快速部署与配置](#快速部署与配置) · [环境变量模板](.env.example) |
| 开发或修改前端页面 | [前端页面与交互设计](docs/FRONTEND.md) · [REST API 契约](docs/API.md) |
| 理解 Caddy、认证、配额与原子写入 | [后端系统架构与 Mermaid 请求图](docs/ARCHITECTURE.md) |
| 接手开发或核对里程碑 | [当前交接](HANDOFF.md) · [路线图](#开发进度与路线图) · [开发计划书](Zotero%20自建同步网站（200G）开发计划书.md) |

## 核心特性

* **扩容申请与审批**：用户可从「我的接入」提交目标总配额并查看处理结果。管理员从总览待办或「账号管理 → 扩容申请」批准、调整额度或驳回。
* **个人传输记录**：「我的接入」展示日志保留期内最近一次成功 ZIP 上传或下载的时间与大小。

* **极简单二进制交付**：基于 Go 1.26 与 `golang.org/x/net/webdav`，搭配纯 Go SQLite 驱动（`modernc.org/sqlite`，无 CGO），零外部数据库依赖，以非 root `scratch` 镜像发布。  
* **强目录隔离（`os.Root`）**：每个账号拥有独立的 `os.Root` 句柄与私有 `.staging/` 暂存区，从文件系统调用层面阻断路径穿越与跨账号符号链接。  
* **SHA-256 校验与原子覆盖**。WebDAV `PUT` 在接收正文时流式计算 SHA-256，再回读暂存文件核对字节数和摘要，校验通过后才替换目标。客户端可选发来 `Content-Digest` 做端到端比对。提交前失败会保留旧附件，重启时清理暂存并对账。
* **三段式并发配额控制**：同时约束「个人逻辑净增量配额」「全局 200 GB 物理预算（含在途预留）」与「磁盘最小可用余量」，定长与 chunked 上传超额均精确返回 HTTP `507`。  
* **防爆破与并发鉴权合并**：网站登录密码与 WebDAV 专用密码严格分离；按 IP 令牌桶限流；同账号同凭据的并发冷启动校验自动合并（Singleflight）并缓存 2 分钟，密码轮换或账号停用立即生效。  
* **全链路同步审计**：SQLite `sync_logs` 与 JSON 结构化日志共享 `request_id`，记录传输字节数、耗时及上传/下载双向中断状态（`aborted=1`），后台自动按 30 天 / 25 万条窗口分批清理。

## 快速部署与配置

如已部署 Caddy，可以只运行应用容器，将应用端口绑定到宿主机回环地址，再由现有 Caddy 反向代理。升级前请从对应的 GitHub Actions 发布记录获取镜像摘要。

以下步骤用于新主机，由仓库 Compose 模板启动 app 和 Caddy 两个服务。

### 前置条件

| 项目 | 要求 |
| :--- | :--- |
| 服务器 | 1 vCPU / 1 GB 内存起步；磁盘按附件量准备（默认预算 200 GB） |
| 操作系统 | Linux（`amd64`），Docker Engine 24+ 与 Compose v2 插件 |
| 域名 | 一个可解析到服务器公网 IP 的域名。Caddy 会为它自动申请 Let's Encrypt 证书 |
| 网络 | 默认模板对外发布 **TCP 80 与 443**，供 HTTP 跳转、HTTPS 与证书验证使用 |
| 镜像 | GitHub Actions 产出的 `ghcr.io/<owner>/<repo>@sha256:...` 摘要 |

> 服务**必须**走 HTTPS。Zotero 移动端直接拒绝明文 HTTP，桌面端也会在「验证服务器」时失败。

### 一、准备数据目录

数据目录保存 SQLite 数据库与全部附件，必须落在持久化的数据盘上，且只允许容器内的 UID `10001` 写入。

```sh
# 假设数据盘已挂载在 /mnt/data
sudo install -d -m 0750 -o 10001 -g 10001 /mnt/data/zotero

# 确认属主正确
ls -ld /mnt/data/zotero          # 期望 10001 10001
```

> 目录**必须预先存在**。Compose 中 `create_host_path: false`，不存在时 `docker compose up` 会直接报错，而不会静默建一个落在系统盘上的目录。

### 二、获取部署文件

需要三个文件，放在服务器同一目录（例如 `/opt/zotero`）：

```
/opt/zotero/
├── docker-compose.yml
├── Caddyfile
└── .env                 # 由 .env.example 复制而来
```

从本地检出的同一版本复制部署文件，首次部署时将环境变量模板另存为 `.env`。

```sh
# 在开发机执行
scp docker-compose.yml Caddyfile .env.example user@服务器:/opt/zotero/

# 在服务器执行
cd /opt/zotero
mv .env.example .env
```

升级时请一并核对 `Caddyfile` 的请求体超时、`docker-compose.yml` 的变量映射和 `.env.example` 的新增选项。保留已有的 `.env` 和数据目录。

### 核心环境变量

| 变量名 | 默认值 | 说明 |
| :---- | :---- | :---- |
| `DATA_DIR` | `/data` | 容器内数据目录（宿主机通过 `APP_DATA_DIR` 挂载持久化数据盘） |
| `ADMIN_INIT_USERNAME` | `admin` | 首次启动创建的管理员用户名（若导入旧 JSON 账号须避免重名） |
| `ADMIN_INIT_PASSWORD` | 无（首次必填） | 首次启动管理员登录密码（12–72 字节），初始化完成后可移除 |
| `DAV_ACCOUNTS_FILE` | 空 | 可选，首次初始化时一次性导入旧版 JSON 账号文件，完成后可清空 |
| `TOTAL_QUOTA_BYTES` | `200000000000` | 全局附件总预算（默认 200 GB），同时作为初始管理员个人配额上限 |
| `MAX_UPLOAD_BYTES` | `500000000` | 单次 WebDAV PUT 文件大小上限（默认 500 MB），超限返回 `413` |
| `REQUEST_READ_TIMEOUT` | `10m` | 单次 HTTP 请求完整读取时限（含请求头与请求体），Caddy 自动增加 1 分钟余量 |
| `MIN_FREE_BYTES` | `5000000000` | 数据盘最小可用空间安全余量（默认 5 GB），不足时返回 `507` |
| `RECONCILE_INTERVAL` | `24h` | 附件用量定时对账间隔。设 `off` 或零时长（如 `0`、`0s`）关闭（启动时仍会对账一次）。对账只校正已用量，不会抬升配额 |
| `MAINTENANCE_DRAIN_TIMEOUT` | `30s` | 进入维护/备份时等待在途写入完成的上限。超时后自动恢复可写并让备份失败，避免服务长期只读 |
| `TRUST_CADDY_PROXY` | `true`（Compose） | 是否信任 Caddy 转发的 `X-Real-IP` 与 `X-Forwarded-Proto`（独立运行默认为 `false`） |
| `SMTP_HOST` | 空 | 留空即**关闭**自助注册与密码找回。填写后才在登录页出现「创建账号」 |
| `SMTP_PORT` | `587` | 邮件服务端口。隐式 TLS 通常为 `465` |
| `SMTP_TLS_MODE` | `starttls` | `starttls`（587）或 `tls`（465，隐式加密） |
| `SMTP_FROM` | 空 | 验证码邮件的发件地址，须与邮件服务商允许的发信域一致 |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | 空 | 邮件服务认证凭据。凭据错误时注册接口返回 503，日志只记录 SMTP 状态码 |
| `REGISTRATION_QUOTA_BYTES` | 空 | 自助注册账号的默认配额，留空取 2 GB 且不超过 `TOTAL_QUOTA_BYTES` |

**`MAX_UPLOAD_BYTES` 的边界行为**：声明长度超限时直接返回 `413`；chunked 上传则在读到超限字节时返回 `413`。被拒绝的覆盖上传会保留原附件，不会留下半成品。

**带宽与超时配比建议**：`REQUEST_READ_TIMEOUT` 覆盖整个上传周期，持续发送不会续期。请使用带单位的正时长（如 `45m` 或 `1h30m`）。例如在 2 Mbit/s 上行带宽下上传 500 MB 理论耗时约 33 分 20 秒，建议设置 `REQUEST_READ_TIMEOUT=45m` 留出波动余量，或相应调低 `MAX_UPLOAD_BYTES`。部署前请先实测客户端到服务器的可持续上传速率，再据此确定两者的配比。

### 三、填写 `.env`
必需项：

```sh
# 从 GitHub Actions 运行摘要中复制的完整摘要引用
# 形如 ghcr.io/yuanhyang/self-sync-webdav@sha256:<64 位十六进制>
# 不能使用 :latest 这类可变标签
APP_IMAGE=

SITE_ADDRESS=zotero.example.com      # 你的域名，不要带协议前缀
APP_DATA_DIR=/mnt/data/zotero        # 第一步创建的目录

# 首次启动必填，12-72 字节
ADMIN_INIT_PASSWORD=换成一个随机长密码
```

其余按需调整，完整清单见[核心环境变量](#核心环境变量)。首次部署建议先保持默认值。

如果镜像包是私有的，请先登录 GHCR。

```sh
# 需要只读的 read:packages 权限 PAT
echo "$GHCR_PAT" | docker login ghcr.io -u <github用户名> --password-stdin
```

### 四、启动并验证

```sh
cd /opt/zotero

# 1. 校验 Compose 语法与变量替换，不启动任何容器
docker compose config --quiet

# 2. 拉取固定摘要的镜像
docker compose pull

# 3. 启动，等待健康检查通过
docker compose up -d --no-build --wait --wait-timeout 150

# 4. 确认容器状态
docker compose ps
```

`--wait` 会等待应用通过健康检查、Caddy 容器进入运行状态。首次启动需要初始化 SQLite 并清理暂存区，`start-period` 给了 120 秒，一般十几秒即可。

逐个确认三个端点：

```sh
# 存活：进程在响应
curl --fail https://zotero.example.com/api/v1/health

# 就绪：初始化与对账完成，可以接受写入
curl --fail https://zotero.example.com/api/v1/ready

# 网页：应返回 index.html
curl --fail --silent https://zotero.example.com/login | head -c 120
```

三者都返回 200 即部署成功。若 `health` 通而 `ready` 返回 503，看 `docker compose logs app` 里的 `initializing` 或 `recovery_required` 提示。

### 五、初始化账号并接入 Zotero

浏览器打开 `https://你的域名/login`，用 `ADMIN_INIT_USERNAME` 与 `ADMIN_INIT_PASSWORD` 登录，然后：

1. 进入 **账号管理**，为使用者建立账号并设置配额；或启用[自助注册](#自助注册)让用户自行申请。
2. 让使用者登录后进入 **我的接入**，点击生成 **WebDAV 专用密码**。该密码只显示一次，务必当场保存。
3. 在 **我的接入** 页复制专属 WebDAV 地址，填入 Zotero（见[首次登录与 Zotero 客户端接入](#首次登录与-zotero-客户端接入)）。

确认可以登录后，从 `.env` 中清空 `ADMIN_INIT_PASSWORD` 并重建容器。密码已持久化在 `accounts.sqlite` 中，删除该变量不影响既有账号：

```sh
sed -i 's/^ADMIN_INIT_PASSWORD=.*/ADMIN_INIT_PASSWORD=/' .env
docker compose up -d
```

### 六、升级与回退

扩容审批引入 SQLite 迁移 008。首次启动含此功能的版本前，请保留可恢复的数据库和附件快照。只认识迁移 007 的旧镜像会拒绝打开已升级的数据库，回退到旧版时须使用相容的恢复点。

镜像按 Commit SHA 打标签、按摘要固定引用，所以升级和回退都只是改一个变量：

```sh
# 升级：把 .env 里的 APP_IMAGE 换成新摘要
sed -i 's|^APP_IMAGE=.*|APP_IMAGE=ghcr.io/yuanhyang/self-sync-webdav@sha256:新摘要|' .env

docker compose pull
docker compose up -d --no-build --wait --wait-timeout 150
curl --fail https://你的域名/api/v1/ready
```

**回退**：把 `APP_IMAGE` 改回上一版摘要，重复上面三条命令。请保留最近几版的摘要记录。

> 回退前确认数据库迁移是否向后兼容。当前迁移只做新增（加表、加列、加索引），旧版本镜像读到新 schema 会因为 `schema_migrations` 版本高于自身支持范围而拒绝启动——这种情况下必须先恢复数据库备份，不能只切镜像。

### 七、备份

维护窗口内的一致性备份通过管理接口完成，快照期间暂停写入但保持读取：

```sh
# 1. 登录拿会话 Cookie
curl -c cookies.txt -X POST https://你的域名/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"你的密码"}'

# 2. 目标须为容器内可写的绝对路径。先将独立备份卷挂载至 /mnt/backup，并授予 UID 10001 写权限。
curl -b cookies.txt -X POST https://你的域名/api/v1/backup \
  -H 'Content-Type: application/json' \
  -d '{"destination":"/mnt/backup/2026-11-30","copy_attachments":true}'
```

仓库默认 Compose 仅挂载数据卷。要把备份保存在宿主机，请先为 app 配置上述备份卷。

响应中的 `writes_paused_ms` 是写入实际停顿的时长。备份完成后，`manifest_path` 指向 `manifest.sha256.json`，其中记录 `database.sqlite` 和已复制附件的相对路径、字节数与 SHA-256。仅备份数据库时，清单只覆盖数据库。

> 备份文件默认**不含加密**。数据库里有 bcrypt 哈希与会话令牌摘要，附件是用户文献原文，落盘前请自行做磁盘加密或加密传输。

#### 验证备份与恢复后的空卷

下面用已发布的应用镜像在独立目录演练。先解密备份（如有加密），将 `SNAPSHOT` 指向包含 `manifest.sha256.json` 的宿主机目录。恢复目标使用新建的空目录，校验时保持离线。备份和恢复目录内的文件需要允许容器 UID 10001 读取。

```sh
set -eu
SNAPSHOT=/mnt/backup/2026-12-07
# APP_IMAGE 使用含 verify-backup 的已发布镜像完整摘要
: "${APP_IMAGE:?请设置已发布镜像摘要}"

docker run --rm --network none --no-healthcheck \
  --mount "type=bind,src=$SNAPSHOT,dst=/snapshot,readonly" \
  "$APP_IMAGE" verify-backup /snapshot

# 在预先准备的数据盘目录下新建空的演练目录
RESTORED=$(sudo mktemp -d /mnt/data/webdav-restore.XXXXXXXX)
sudo install -m 0600 "$SNAPSHOT/database.sqlite" "$RESTORED/accounts.sqlite"
if sudo test -d "$SNAPSHOT/attachments"; then
  sudo cp -a "$SNAPSHOT/attachments/." "$RESTORED/"
fi
sudo chown -R 10001:10001 "$RESTORED"

docker run --rm --network none --no-healthcheck \
  --mount "type=bind,src=$SNAPSHOT,dst=/snapshot,readonly" \
  --mount "type=bind,src=$RESTORED,dst=/restored,readonly" \
  "$APP_IMAGE" verify-backup /snapshot /restored
```

两次校验都成功后，再以恢复目录启动独立实例，验证账号登录和附件下载。校验遇到缺失、多余或内容不匹配的文件，或附件目录结构不合法时，会以非零状态退出。完整空卷校验要求原备份启用了 `copy_attachments`。此命令验证文件字节和目录结构，SQLite 的逻辑结构可另用 `PRAGMA integrity_check` 验证。早期备份没有原始 SHA-256 清单，无法使用该命令追溯生成时的文件完整性。

### 八、排障

| 现象 | 排查方向 |
| :--- | :--- |
| 证书申请失败 | 80 端口未开放，或域名未解析到本机。看 `docker compose logs caddy` |
| `ready` 长期 503 `initializing` | 数据盘初始化慢或权限不足。确认目录属主是 `10001` |
| `ready` 返回 `recovery_required` | 文件已替换但记账失败。修好数据库写入后重启，启动时按磁盘实值重建用量 |
| Zotero「验证服务器」失败 | 地址必须填 `https://域名/dav/用户名`，不要带 `/zotero/`；密码用的是 DAV 专用密码而非登录密码 |
| 上传返回 507 | 个人配额、全局预算或磁盘安全余量三者之一不足 |
| 上传返回 413 | 超过 `MAX_UPLOAD_BYTES`（默认 500 MB） |
| 上传返回 408 | 单次请求超过 `REQUEST_READ_TIMEOUT`（默认 10 分钟）。见[带宽与超时配比建议](#核心环境变量) |
| 上传返回 400 且响应含 `Content-Digest` | 核对摘要是否为单个 `sha-256=:Base64摘要:`，并确认摘要针对本次 PUT 的完整字节。Zotero 原生同步可直接省略该字段 |
| 上传返回 500 且响应为 `Staged attachment integrity check failed` | 暂存文件回读摘要与已收到的内容不一致，旧附件仍可读取。若重试仍失败，检查服务器数据盘 |
| 大量 429 | 触发了 IP 限流。确认 `TRUST_CADDY_PROXY=true` 且 `app:8080` 未对外暴露 |

**务必保持 `app:8080` 不对外映射。** 该端口无 TLS，且信任 Caddy 覆写的 `X-Real-IP`；一旦暴露，外部可以伪造 `X-Real-IP` 绕过限流。


### 首次登录与 Zotero 客户端接入

1. **管理员登录**：通过 HTTPS 向 `POST /api/v1/auth/login` 提交 `{"username":"admin","password":"..."}`，保存响应中的 `__Host-zotero-session` Cookie（有效期 8 小时）与 `data.user_id`。  
2. **签发 WebDAV 密码**：携带该 Cookie 调用 `POST /api/v1/users/{id}/issue-dav-password`，将返回的 `data.dav_password` 妥善保存至密码管理器。  
3. **配置 Zotero 客户端**：  
   * **桌面端**：设置 → 同步 → 文件同步选择 WebDAV，协议选 `https`，地址栏填写 `你的域名/dav/用户名`。Zotero 会自动追加 `/zotero/`。填入用户名与刚签发的 DAV 密码并点击「验证服务器」。
   * **iOS / Android**：点击文献库列表上方的齿轮图标 →「Account」→ 在「File Syncing」下为「My Library」选择 WebDAV，填写同一 HTTPS 地址与凭据。移动端不提供网页端的 WebDAV 附件访问，且**强制要求 HTTPS**（明文 HTTP 被系统默认策略阻止）。参见 [Zotero 移动端 WebDAV 配置说明](https://forums.zotero.org/discussion/125242/how-to-setup-webdav-server-on-ios-or-in-webbrowser) 与 [移动端 HTTPS 要求](https://www.zotero.org/support/kb/webdav_and_https)。  
4. **凭据轮换**：调用 `reset-dav-password` 后旧密码立即失效，各同步设备需更新为新密码。数据库只保存密码哈希与会话令牌摘要。

**旧版 JSON 账号平滑升级**：首次启动 SQLite 版本前将 `DAV_ACCOUNTS_FILE` 指向旧文件（如 `/data/dav-accounts.json`）且保证管理员名不冲突。导入会保留原有 DAV bcrypt 哈希、配额与附件目录；初始化完成后即可清空该变量，后续启动以 `accounts.sqlite` 为准，旧文件不会覆盖已轮换的凭据。备份应包含账号数据库与附件，正式数据迁入前仍需完成恢复演练。

### 自助注册

在部署机的 `.env` 中设置 `SMTP_HOST`、`SMTP_FROM`，并按邮件服务商要求设置 `SMTP_USERNAME` 和 `SMTP_PASSWORD`。默认连接端口为 `587`，使用 STARTTLS。邮件服务使用隐式 TLS 时，设置 `SMTP_TLS_MODE=tls` 和对应端口（通常为 `465`）。应用启动后，登录页即可显示「创建账号」。留空 `SMTP_HOST` 可关闭自助注册。

在「账号管理 → 注册设置」里，管理员可以切换邀请码必填或选填，并生成及撤销邀请码。默认必填。每个邀请码仅可使用一次，生成后 7 天内有效。两种模式均需要邮箱验证码。新用户以普通用户身份开通，默认配额为 2 GB（2,000,000,000 字节，受总配额限制），可通过 `REGISTRATION_QUOTA_BYTES` 设置。管理员手动新建账号时，表单也预填 2 GB，可单独调整。注册后，用户用用户名登录，再到「我的接入」生成 WebDAV 专用密码。

验证码有效期为 10 分钟，每次发送后至少等待 60 秒才能重发，单个验证码最多允许 5 次错误尝试。进程重启后，尚未使用的邮箱验证码需要重新发送。注册设置和邀请码保存在 SQLite 中。

## 本地开发、测试与 CI/CD

### 本地运行与测试

```sh
# 运行全量 Go 单元测试与集成测试
make test

# 在 backend 目录运行静态检查
cd backend && go vet ./...

# 安装前端依赖、运行测试并构建静态产物（含 150 KB gzip 首屏预算检查）
make web-install
make web-test
make web-build
```

在 `backend/` 目录直接启动服务前，将 `DATA_DIR` 指向已有可写目录并设置 `ADMIN_INIT_PASSWORD`，执行 `go run ./cmd/server` 即可在 `http://localhost:8080/api/v1/health` 验证存活。

对已部署或本地启动的服务执行 WebDAV 冒烟测试（自动访问 `zotero/`、上传、下载比对并清理探针 `.prop` 文件）：

```sh
read -rs -p 'DAV password: ' SMOKE_DAV_PASSWORD
export SMOKE_DAV_PASSWORD
SMOKE_DAV_URL=https://zotero.example.com/dav/alice/ SMOKE_DAV_USER=alice make smoke
unset SMOKE_DAV_PASSWORD
```

### 自动化测试覆盖重点

* **Zotero 协议回归（`zotero_protocol_test.go`）**：模拟 Zotero 客户端 `webdav.js` 的服务器验证、`.zip`/`.prop` 往返、已有元数据时先删 `.prop` 再覆盖 `.zip` 的中间态、50 MB 附件哈希核对及孤儿清理 `Depth: 1` 前缀校验。这些是模拟请求的测试，真机验收仍见路线图。
* **并发配额与中断保护（`dav_upload_test.go`、`store_test.go`）**：覆盖定长与 chunked 上传的并发全局预留争用、单文件大小上限（413）、真实 TCP 超时（408）及断线覆盖保留旧附件。  
* **进程崩溃恢复（`crash_recovery_test.go`）**：通过子进程在「暂存写一半」和「原子替换后、SQLite 记账前」两个临界点强制退出，验证同卷重启后的文件完整性、暂存清理与配额自愈。  
* **安全与审计（`dav_isolation_test.go`、`rate_limit_test.go`、`audit_*_test.go`）**：覆盖跨账号符号链接拦截、IP 限流、冷缓存并发鉴权合并、审计中断标记与过期日志自动清理。

### GitHub Actions 与镜像发布

* **Pull Request**：自动运行 `make test`、`go vet ./...`、`make test-race`，构建 `linux/amd64` 生产镜像，并拉起 `app + caddy` Compose 栈执行健康检查与 `make smoke`。
* **Push 到 `main`**：执行上述全部验证，通过后将同一份已验证镜像以完整 Commit SHA 推送至 GHCR，并在工作流摘要中输出可直接用于生产的 `ghcr.io/yuanhyang/self-sync-webdav@sha256:...` 镜像摘要。发布权限仅授予 `main` 的工作流任务。

## 开发进度与路线图

详细工程规范与验收标准见 [Zotero 自建同步网站（200G）开发计划书](./Zotero%20%E8%87%AA%E5%BB%BA%E5%90%8C%E6%AD%A5%E7%BD%91%E7%AB%99%EF%BC%88200G%EF%BC%89%E5%BC%80%E5%8F%91%E8%AE%A1%E5%88%92%E4%B9%A6.md)。勾选表示该条目已完成，实现与集成验收分别记录。

### Phase 1 · WebDAV 核心、镜像交付与恢复演练

- [x] Go 服务骨架、SQLite WAL 迁移、数据卷独占锁、健康/就绪探针与优雅停机  
- [x] `os.Root` 账号目录隔离、跨根符号链接拦截、流式暂存与原子替换  
- [x] 用户净增量配额、全局 200 GB 物理预留、磁盘安全余量与定长/分块 507/413/408 处理  
- [x] Zotero 协议全方法支持（`OPTIONS`/`PROPFIND`/`MKCOL`/`HEAD`/`GET`/`PUT`/`DELETE`）与协议回归测试  
- [x] 网站与 DAV 凭据分离、一次性密码签发/重置、IP 限流、并发 bcrypt 合并与缓存  
- [x] `sync_logs` 同步审计、双向中断标记、后台分批保留清理与进程崩溃恢复测试  
- [x] 非 root 多阶段 Dockerfile、Caddy Compose 编排与 GitHub Actions 自动验证并发布 GHCR 摘要  
- [x] 验证 CI 构建的应用镜像可以按 GHCR 摘要部署
- [x] 验证宿主机 Caddy 反向代理和 HTTPS 就绪检查
- [ ] 在全新空主机独立复现仓库模板部署
- [ ] Zotero 桌面端、iOS、Android 真机接入同一 HTTPS 地址并完成 50 MB 附件跨设备 SHA-256 验收  
- [ ] 按生产方案完成包含数据库、附件和密钥的加密备份与空卷恢复验收

### Phase 2 · Web 管理后台与 200 GB 仪表盘

- [x] 管理员只读 API：`GET /api/v1/stats/overview`、`GET /api/v1/users`、`GET /api/v1/logs`（含 `before_id` 游标翻页）
- [x] 数据库读写分池：写池单连接，读池 `mode=ro` 多连接，使鉴权与后台查询不再排在写事务之后；会话查询升级为 `SessionPrincipal`，中间件拆为 `requireAuth` 与 `requireAdmin`  
- [x] 存储层支持运行时账号管理：动态建号、`writeMu` 内调额、逐账号对账（`ReconcileAll`）；DAV 端点按需创建，停用账号即时失效  
- [x] 账号变更 API 与定时对账：`POST /api/v1/users`、`PATCH /api/v1/users/{id}`、`POST /api/v1/auth/logout`，以及每日磁盘对账调度器（`RECONCILE_INTERVAL`，设 `0` 可关闭）
- [x] 普通用户自助接口：`GET /api/v1/me`、`POST /api/v1/me/dav-password`。位于独立的 `self` 包，通过会话识别当前用户。凭据生成抽到 `credential` 包，管理端与自助端共用同一套生成规则与 bcrypt 成本
- [x] 包结构分层：`httpx`（响应信封契约）、`auth`（会话与身份中间件）、`admin`（账号、报表、审计、运维）。普通用户自助操作由 `self` 包提供
- [x] 账号空间回收与网页密码重置：`DELETE /api/v1/users/{id}/attachments`（仅停用账号，需 `confirm` 回显账号名）、`POST /api/v1/users/{id}/reset-web-password`（同时清除会话）
- [x] 写入锁细化：账号级 `RWMutex` + 目标级锁。不同附件可并发上传，同名写入仍串行；对账与清理取写锁独占。测速：另一附件上传由 278 ms 降至 7.8 ms
- [x] 维护模式与热备份：写入闸门（`active → draining → maintenance`）、`POST /api/v1/backup` 经 `VACUUM INTO` 交出数据库与附件的一致快照。维护窗口内可读取，测试覆盖快照数据库的重新打开与查询。原有交接记录载明测试卷恢复后附件哈希一致，生产加密备份恢复仍待验收。
- [x] 响应式页面与交互设计，覆盖桌面、分屏与手机布局
- [x] 实现登录、注册、密码找回、我的接入、存储总览、账号管理、同步日志和运维备份页面
- [x] 通过 `go:embed` 将前端构建产物内嵌入单二进制镜像
- [ ] 用 50 MB 测试子账号完成端到端验收
- [x] 自助注册与密码找回：SMTP 邮箱验证码、邀请码（必填/选填可切换）、6 位码 10 分钟有效与 5 次尝试上限、按邮箱限流

### 运维大屏与原 Phase 3 范围

外部监控系统可按成功请求的完成时间统计传输量，结合就绪探针、HTTPS 和数据盘状态判断服务是否可用。建议分别展示原始状态码、重试结果与告警。一次认证质询、一次元数据探测未命中或一段零流量都不足以判定同步失败。

| 原计划项 | 当前状态 |
| --- | --- |
| 网页 PDF 预览、阅读接口、PDF.js | 已取消，节省公网带宽 |
| 服务端保存 Zotero API Key、增量同步题名和作者、建立附件映射 | 尚未实现。个人库元数据继续由 Zotero 官方同步 |
| 只读孤儿附件报告 | 尚未实现。已有的 `PROPFIND` 回归测试覆盖客户端列举附件的协议行为 |

## 参考资料

| 参考项目 / 文档 | 借鉴与对照说明 |
| :---- | :---- |
| [Zotero 官方同步文档](https://www.zotero.org/support/sync) | 明确官方元数据同步与个人库 WebDAV 附件同步的分工与边界；群组库不支持 WebDAV |
| [Zotero 客户端 webdav.js](https://github.com/zotero/zotero/blob/main/chrome/content/zotero/xpcom/storage/webdav.js) | 按客户端真实请求序列编写服务器验证、`.prop`/`.zip` 覆盖与孤儿清理回归测试。附件队列默认并发为上传 2、下载 4；本项目的凭据校验合并是独立设计，不复刻该常量 |
| [zotero-webdav-server](https://github.com/rlan/zotero-webdav-server) | 参考 Compose 环境变量注入、持久卷与 `/zotero/` 目录组织；上游在 Caddy 内直接完成 Basic Auth 与 WebDAV 并经 Tailscale 提供 HTTPS，本项目改由 Caddy 反代并管理请求超时，认证、配额与写入统一收口至 Go 后端 |
| [SFTPGo WebDAV 实现](https://github.com/drakkan/sftpgo/blob/v2.7.6/internal/webdavd/handler.go) | 参考「打开写入文件前先做权限和配额检查」的顺序；上游依赖的处理器对成功 PUT 统一返回 201 且不把配额不足映射为 507，因此本项目的 `201`/`204` 与 `507` 由自己的处理器实现，以保证旧文件不提前移走 |
| [Go `os.Root`](https://pkg.go.dev/os#Root) / [`x/net/webdav`](https://pkg.go.dev/golang.org/x/net/webdav) / [`bcrypt`](https://pkg.go.dev/golang.org/x/crypto/bcrypt) | 核心沙箱隔离、WebDAV 目录/读取协议与密码哈希基础组件 |
| [Docker Buildx `imagetools`](https://docs.docker.com/reference/cli/docker/buildx/imagetools/inspect/) | 向 GHCR 查询已发布镜像的 manifest 摘要 |

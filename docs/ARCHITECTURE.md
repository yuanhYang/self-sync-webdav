# 后端系统架构

本文描述已实现的请求路径、存储提交过程和认证边界。[项目首页](../README.md) · [REST API 契约](API.md)

## 请求拓扑与网络边界

下图展示仓库 Compose 模板。复用宿主机 Caddy 时，请将应用容器的 8080 端口映射到宿主机回环地址，并让 Caddy 反向代理到该地址。

```mermaid
flowchart TB
    subgraph Clients["客户端层"]
        Zotero["Zotero 客户端<br/>Desktop / iOS / Android"]
        Admin["用户与管理员 · 自助和管理 API"]
    end

    subgraph Edge["边缘代理 (仅对外开放 80 / 443)"]
        Caddy["Caddy 2 (:80 / :443)<br/>TLS 终止 · 覆写 X-Real-IP<br/>请求体读超时 = 后端时限 + 1m"]
    end

    subgraph App["Go 应用 (app:8080 · 非 root UID 10001 · 单实例卷锁)"]
        Probe["/api/v1/health · /api/v1/ready<br/>存活与启动对账探针"]
        DAV["/dav/{user}/*<br/>限流 → Basic Auth → 凭据合并缓存<br/>方法分派 → 自定义流式 PUT"]
        API["/api/v1/*<br/>HTTPS 校验 → CSRF 防护<br/>会话鉴权 → 自助 / 管理 API"]
    end

    subgraph Data["200 GB 持久化数据盘 (/data)"]
        SQLite[("accounts.sqlite (WAL)<br/>users · sessions · sync_logs")]
        FS["账号目录隔离 (每账号独立 os.Root)<br/>.self-sync-webdav.lock<br/>{user}/.staging/.tmp-* (私有)<br/>{user}/zotero/*.zip 与 *.prop"]
    end

    Zotero -->|HTTPS + Basic Auth| Caddy
    Admin -->|HTTPS + Session Cookie| Caddy
    Caddy -->|Compose 内部网络 HTTP| Probe
    Caddy -->|Compose 内部网络 HTTP| DAV
    Caddy -->|Compose 内部网络 HTTP| API

    DAV -->|鉴权查询 · 写入审计 · 更新用量| SQLite
    DAV -->|流式暂存 · Root.Rename 原子提交| FS
    API -->|会话 · 账号 · 审计查询| SQLite
    API -->|读取用量 · 管理账号存储与备份| FS
```

## 后端代码分层

后端采用严格单向依赖，按职责拆分为以下核心包（位于 `backend/`）：

| 目录 / 包 | 核心职责 |
| :---- | :---- |
| `cmd/server` | 程序入口、配置强校验、数据卷独占锁、就绪状态机（`initializing` / `ok` / `recovery_required`）、优雅停机与后台日志清理调度 |
| `internal/dav` | WebDAV 路由与方法白名单分派、Basic Auth 与路径账号一致性校验、Singleflight 凭据缓存、自定义流式 `PUT`（含条件请求 `If-Match`/`If-None-Match`）与请求审计包装 |
| `internal/storage` | 基于 `os.Root` 的账号目录沙箱、流式暂存与原子替换、`committed`/`reserved`/`unwritten` 三段并发配额预留、跨平台磁盘余量查询及启动对账 |
| `internal/auth` | Web 登录与 8 小时服务端会话管理、HTTPS 与跨站请求检查、用户及管理员权限校验 |
| `internal/self`、`internal/admin` | 当前用户资料和凭据自助服务；管理员账号维护、总览、日志、维护窗口和备份 |
| `internal/credential`、`internal/httpx` | 密码生成与哈希；REST 请求解码和响应信封 |
| `internal/httpguard` | 基于 IP 的令牌桶限流（登录、DAV 普通请求、DAV bcrypt 校验三档隔离）、全局 bcrypt 并发槽位控制与可信代理头（`X-Real-IP` / `X-Forwarded-Proto`）解析 |
| `internal/repository` | SQLite WAL 连接管理、版本化 SQL 迁移（当前 `001`–`006`，按序自动应用）与数据访问层（唯一允许编写 SQL 的包） |
| `internal/audit` | WebDAV 审计事件领域模型（`SyncEvent`） |

## 核心工程机制

### 目录隔离与单实例锁

* 服务启动时在 `DATA_DIR` 下持有 `.self-sync-webdav.lock` 排他文件锁（Linux `flock` / Windows `LockFileEx`），确保同一数据卷仅由一个应用实例独占，防止多实例并发破坏进程内配额预留与暂存区。
* 每个账号目录均通过 `os.Root` 打开，WebDAV 视图仅暴露 `/zotero/` 集合；`.staging/` 私有暂存目录与 `accounts.sqlite` 对 WebDAV 完全不可见。任何跨根符号链接、含 `%2f` 或非法路径段的请求均会被直接拒绝，启动对账也会拦截非法符号链接。

**运行时账号管理**：账号不再只在启动时按静态快照打开。

* `Store` 在生命周期内保留数据根 `os.Root`，新增账号时在其下创建目录并注册，无需重启服务。
* DAV 请求先按路径账号查询当前有效的凭据哈希，再校验密码。停用账号后，后续请求无法取得有效哈希；轮换密码后，旧哈希的验证缓存失效。
* 改配额走 `writeMu`：调额期间该账号没有在途 PUT/DELETE 能改变已用量，检查与 SQLite 写入在同一临界区内完成，失败则内存中的上限保持不变。若新上限低于已提交用量，返回 `ErrQuotaBelowUsage` 拒绝。
* 不同附件可并发上传，同一目标的变更串行提交；账号调额、清理和对账取得该账号的独占锁。替换文件与更新内存计数在存储锁内完成，同一账号的 SQLite 用量缓存写入串行执行。

### 原子提交、故障降级与崩溃恢复

* **自定义 PUT 提交链路**：校验单文件上限与 HTTP 条件头 → 持有账号共享锁与同名目标锁，检查旧文件并预留配额 → 流式写入同盘 `.staging/.tmp-*` → 校验定长字节数与上下文取消 → `file.Sync()` 与 `file.Close()` → `Root.Rename` 原子替换目标 → 同步目录（`fsync`）→ 更新 SQLite `users.used_bytes` 缓存。PUT 成功时返回已提交版本的 `ETag`，客户端可在后续覆盖请求中用 `If-Match` 校验版本。
* **上传完整性**。客户端可选在请求头或 Trailer 中提交单个 `Content-Digest: sha-256=:<Base64 摘要>:`。请求头格式在接收正文之前校验，Trailer 和摘要匹配在读完正文后校验。格式错误或不匹配返回 400，`storage_reason` 分别为 `content_digest_format` 和 `content_digest_mismatch`。
* 服务端流式计算正文的 SHA-256，在 `Sync` 后回读暂存文件并比对哈希和字节数，通过后关闭文件并提交。暂存文件不匹配返回 500，日志原因为 `staged_sha256_mismatch`，并记录同一 `request_id` 的错误事件。回读可能命中操作系统页缓存，用于提交前核对暂存文件，无法确认物理介质或云块存储的完整性。客户端省略摘要时，检查从服务端收到的字节开始。
* **失败保护与自愈**：提交前发生客户端断线、读取超时（408）、超额（507）、超过单文件上限（413）或完整性校验失败，原附件的 SHA-256、inode 与 mtime 均保持不变，临时文件立即清除且预留释放。若文件替换已完成但 SQLite 记账失败，服务将保留已提交文件并进入 `recovery_required` 状态（`/api/v1/ready` 返回 `503`，暂停所有写入、保持已有附件可读），恢复数据库后重启即可自动按磁盘实值重建用量缓存。

### 三段式并发配额与磁盘保护

* **个人逻辑配额**：按已提交用量、同账号其他在途上传的净增长预留及本次净增长 `max(0, 新长度 - 旧长度)` 检查，缩小文件释放的空间在原子提交后才对其他请求生效。
* **全局物理预算与磁盘余量**：全局维护 `committed`（已提交）、`reserved`（在途总预留）和 `unwritten`（已承诺但尚未落盘的字节）。每次预留同时核对 `TOTAL_QUOTA_BYTES` 与文件系统实时可用空间（扣除 `MIN_FREE_BYTES` 安全余量及 `unwritten`，避免对已落盘的暂存字节重复扣减）。
* **定长与分块兼顾**：声明 `Content-Length` 的上传在写入前一次性预留；chunked（未知长度）上传在写入每块数据前增量预留。

### 鉴权、限流与代理信任边界

* **凭据分离**：Web 登录密码与 DAV 密码独立存储 bcrypt 哈希。新账号签发 DAV 密码前拒绝所有 WebDAV 登录；签发与重置生成的随机密码仅在本次 HTTPS 响应中返回一次，绝不写入日志或数据库明文。
* **并发校验合并**：针对 Zotero 客户端同步时的并发请求突发，同一账号同一凭据的并发冷校验会复用同一个 bcrypt 计算并缓存 2 分钟；每次请求仍实时查询 SQLite 的 `is_active` 与当前哈希，因此重置密码或停用账号会立即生效。
* **三档 IP 限流与代理信任**：

| 限流维度 | 突发上限 | 补充速率 | 超限响应 |
| :---- | :---- | :---- | :---- |
| Web 登录（`/api/v1/auth/login`） | 10 次 | 每 15 秒 1 次 | `429 + Retry-After` |
| WebDAV 普通请求（`/dav/*`） | 120 次 | 每秒 30 次 | `429 + Retry-After` |
| WebDAV bcrypt 校验（冷缓存） | 12 次 | 每 2 秒 1 次 | `429 + Retry-After`（并发槽位耗尽返 `503`） |

仓库 Compose 模板仅对外暴露 Caddy 的 80/443 端口，**保持 `app:8080` 仅供 Compose 内部网络访问**，并设置 `TRUST_CADDY_PROXY=true` 信任 Caddy 覆写的 `X-Real-IP` 与 `X-Forwarded-Proto`。

信任代理头的两个方向都不能配错：

* **开启代理信任但端口对外直连**：外部客户端可伪造 `X-Real-IP` 绕过限流，或伪造 `X-Forwarded-Proto` 绕过 HTTPS 校验。
* **在 Caddy 后关闭该选项**：所有 DAV 请求会共用 Caddy 容器的 IP，从而共享同一份限流额度；网页账号接口也会因看不到转发协议而拒绝请求。

独立直连运行时默认关闭该选项，改为读取真实对端地址。

### 同步审计与保留策略

* `sync_logs` 表记录所有已认证的 WebDAV 请求（含 507 配额拒绝），与 stdout JSON 日志共用 `request_id`，不包含查询串、请求体或认证头。
* 容器 JSON 日志另记 `auth_result`（缺少凭据、凭据被拒绝、认证成功）和 `storage_reason`（账号配额、全局配额、磁盘余量）。大屏使用从签名 Cookie 和目标账号派生的 `client_scope` 关联认证请求。旧日志或未回传 Cookie 的客户端缺少关联证据时保留“结果未知”。
* **双向中断标记**：下载发生写错误或实际写出字节小于 `Content-Length`，或上传提前结束、取消、读取超时时，均标记 `aborted=1`（上传中断时状态码为 `400` 或 `408`，提交字节数为 `0`）。用 `WHERE aborted = 1` 一次可查两个方向的中断记录。
* **有界保留**：服务启动时及运行期间每 5 分钟分批清理早于 30 天或超出最近 25 万条窗口的记录；优雅停机时等待在途请求完成审计写入后再关闭 SQLite。

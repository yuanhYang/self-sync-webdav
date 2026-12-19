# **Zotero 自建同步网站（200G）开发计划书与工程规范（Go 一体化方案）**

## 交付状态

本文保留原始设计、示例 Schema 与启动提示。现行接口、部署方式和未完成的验收分别见 [API 契约](docs/API.md)、[后端架构](docs/ARCHITECTURE.md)和 [README 路线图](README.md#开发进度与路线图)。

- **已实现**　WebDAV 同步、账号与配额管理、响应式后台、维护与快照备份。生产镜像经 GitHub Actions 验证后按 GHCR 摘要部署。
- **待验收**　真机跨端附件哈希、50 MB 配额子账号全流程、盘外加密备份空卷恢复，以及在全新主机复现部署。
- **范围变更**　因公网带宽限制，取消网页 PDF 预览、阅读接口与 PDF.js 性能验收。服务端元数据同步和只读孤儿附件报告尚未实现。

# **一、项目概述与方案一架构定型**

## **1.1 项目目标**

* 利用现有公网 IP、服务器与 200GB 存储空间，构建一个私有 Zotero 附件同步与文献管理网站。  
* 采用“Zotero 官方免费元数据同步（Data Sync）+ 自建 WebDAV 附件同步（File Sync）+ 自研 Web 管理后台”的架构。
* 适用边界：Zotero 原生 WebDAV 仅支持个人文献库（My Library），不支持群组库（Group Libraries）。

## **1.2 方案一技术栈锁定（推荐版本与选型理由）**

| 架构层级 | 推荐选型 | 选型理由与优势 |
| :---- | :---- | :---- |
| **反向代理与 HTTPS** | Caddy 2 | 独立部署模板使用 Caddy 容器，也可使用宿主机 Caddy 终止 TLS。可选的 DNS-01 方案须在发布端构建带对应 DNS 提供商模块的镜像。 |
| **后端与 WebDAV** | Go 1.26、net/http、golang.org/x/net/webdav | 应用接管 PUT，其他支持的方法复用 WebDAV 处理器。所有文件操作在用户专属 os.Root 内完成，包括提交时的 Root.Rename。 |
| **数据库与驱动** | SQLite 3（WAL 模式）+ modernc.org/sqlite | 纯 Go 无 CGO 驱动，支持静态单二进制交叉编译与极简 Docker 镜像，零额外数据库运维成本。 |
| **前端界面** | React 19、TypeScript、Vite、Tailwind CSS | 响应式管理后台，构建产物通过 go:embed 内嵌至 Go 二进制，随应用镜像发布。 |
| **日志与安全** | log/slog、bcrypt、AES-256-GCM | 标准库 log/slog（JSON 结构化日志）、bcrypt（密码哈希）、AES-256-GCM（Zotero API Key 加密存储）。 |
| **部署编排** | Docker \+ Docker Compose | 容器非 root 运行，将宿主机 200G 数据盘持久化挂载至 /data。 |

## **1.3 请求流量与系统边界**

* Caddy 与 app 使用 Compose 内部网络。Caddy 反代至 `app:8080`，Go 监听 `:8080`，宿主机仅发布 Caddy 的 HTTP/HTTPS 端口。
* Go 服务按路径分流：  
  * `/dav/:username/*` 统一进行限流、Basic Auth、用户名匹配和根目录隔离。PUT 交给应用上传处理器。OPTIONS、PROPFIND、MKCOL、HEAD、GET、DELETE 交给受限文件系统上的 WebDAV 处理器。显式限定方法集合并据此生成 OPTIONS。
  * 2\. /api/v1/\* \-\> REST API 中间件链（Request ID \-\> JWT/Cookie 鉴权 \-\> 角色权限校验 \-\> 业务逻辑）。  
  * 3\. /\* \-\> 前端 SPA 静态资源（支持前端路由 History Fallback）。

## 1.4 Docker 镜像发布与云端部署

仓库模板提供 app 和 caddy 两个服务。SQLite、迁移和前端静态资源随应用交付，SQLite 数据库和附件写在宿主机持久化数据盘。首版运行一个 app 实例独占该数据目录，以保证进程内预留互斥有效。

1. 由 GitHub Actions 构建生产应用镜像。PR 分步运行 Go 测试、go vet、镜像构建和 Caddy 健康检查。推送到 `main` 时执行相同检查，通过后将测试使用的同一个镜像按完整提交 SHA 打标签并推送到 GHCR，再从 registry 的 manifest 查询并输出摘要。首版目标为 Linux amd64，CI 与生产模板固定使用同一 Caddy 镜像摘要。
2. 发布包包含 `docker-compose.yml`、`Caddyfile`、配置模板及镜像摘要。生产 Compose 仅声明 `image:`。首次上线在服务器准备域名、80/443 入站、Docker Engine 和 Compose 插件。私有仓库使用只读拉取凭据登录；应用密钥在云端单独配置。
3. 显式绑定已挂载的数据盘到 app 的 `/data`，检查挂载点、实际可用空间和应用用户 UID/GID 10001 的写权限，避免把附件写到系统盘。为 Caddy 的 `/data` 和 `/config` 使用独立持久卷。就绪接口 `/api/v1/ready` 在清理暂存和对账完成前返回 HTTP 503，成功后返回 200。Docker 使用该接口判定容器健康。
4. 在发布包目录执行以下命令。将 app 和 caddy 的镜像引用固定为各自的 `仓库@sha256:摘要`，先检查健康状态，再从公网验证 HTTPS 和 WebDAV。

```sh
docker compose config --quiet
docker compose pull
docker compose up -d --no-build --wait --wait-timeout 150
docker compose ps
```

升级前确认备份可恢复并记录上一版镜像摘要和配置。更新摘要后重复上述流程。数据库迁移与旧版兼容时可切回上一版；不兼容时按对应恢复点恢复数据库、附件和密钥，核对恢复点之后的写入再开放服务。


# **二、仓库目录结构与分层依赖规范**

## **2.1 Monorepo 目录结构**

```
zotero-sync-web/
├── AGENTS.md                    # 项目代理规则，子代理仅可使用 gpt-6.2-sol
├── .github/workflows/          # 镜像构建、容器验证和 GHCR 发布
├── Dockerfile                   # 测试、静态构建和非 root 应用镜像
├── .cursorrules                 # AI 编程工具（Cursor/Claude Code 等）强制规范文件
├── .env.example                 # 环境变量模板（严禁提交真实 .env）
├── docker-compose.yml           # Caddy + Go 应用容器编排
├── Caddyfile                    # HTTPS、大文件上传与超时配置
├── Makefile                     # 常用开发、测试、构建、冒烟脚本入口
├── backend/
│   ├── go.mod
│   ├── cmd/server/main.go       # 程序入口、依赖注入与优雅停机（Graceful Shutdown）
│   ├── migrations/              # 版本化 SQL 迁移脚本（如 001_init.sql）
│   └── internal/
│       ├── config/              # 环境变量解析与启动强校验
│       ├── model/               # 数据实体与 DTO 定义
│       ├── repository/          # SQLite 数据访问层（唯一允许写 SQL 的层）
│       ├── service/             # 核心业务逻辑（用户、配额对账、Zotero API 联动）
│       ├── webdav/              # WebDAV 适配器、目录隔离、流式配额拦截
│       ├── handler/             # Gin HTTP 路由与参数绑定
│       └── middleware/          # RequestID、slog 日志、限流、Auth、CORS
└── frontend/
    ├── package.json
    ├── tsconfig.json            # 开启 strict: true
    └── src/
        ├── api/                 # 统一 HTTP 客户端与接口封装
        ├── types/               # 与后端 DTO 对齐的 TypeScript 类型定义
        ├── components/          # 通用 UI 组件
        ├── pages/               # 登录、仪表盘、用户管理、接入向导、注册与找回密码
        └── hooks/               # 自定义状态与请求 Hooks
```

## **2.2 分层依赖铁律**

* 严格遵循单向依赖：handler / webdav \-\> service \-\> repository \-\> SQLite。  
* 禁止 handler 层直接拼接 SQL 或操作文件系统；禁止 repository 层包含业务权限或配额判断；禁止包之间出现循环依赖。

# **三、核心开发规范（Vibe Coding 强制执行）**

## **3.1 Go 后端编码与并发规范**

* **代码风格与静态检查**：所有提交必须通过 gofmt、goimports 与 golangci-lint（至少开启 errcheck、govet、staticcheck、revive）。  
* **错误处理规范**：  
  * 严禁静默吞掉错误（禁止无理由使用 \_ \= fn()）。  
  * 跨层传递错误必须使用 fmt.Errorf("操作上下文: %w", err) 包装。  
  * 对外接口统一使用自定义 AppError（含 HTTPStatus、Code、Message），绝不将原始 SQL 报错、文件路径或堆栈暴露给前端。  
* **SQLite 并发防锁死规范**：  
  * 初始化连接时强制开启：PRAGMA journal\_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA busy\_timeout=5000; PRAGMA foreign\_keys=ON;。  
  * 写连接池限制为一个连接，读写分池时为各连接应用相应 PRAGMA。对短时 SQLITE_BUSY 设置有界重试，避免在接收上传期间持有数据库写事务。
* **流式 I/O 与上下文规范**：  
  * 所有数据库查询与外部 HTTP 调用必须透传 context.Context 并设置超时。  
  * 处理 PDF/.zip 附件上传下载时严禁使用 io.ReadAll 全量读入内存，必须采用流式 io.Copy，确保单机小内存服务器稳定处理百兆级文件。  
* **配置与优雅停机**：  
  * 所有敏感参数与路径通过环境变量注入（JWT\_SECRET、ENCRYPTION\_KEY、DATA\_DIR、TOTAL\_QUOTA\_BYTES、ADMIN\_INIT\_PASSWORD 等），启动时缺失必填项直接 panic/exit 并打印明确提示。  
  * 监听 SIGINT/SIGTERM，执行 http.Server.Shutdown(ctx) 等待正在进行的 WebDAV 大文件传输完成后再退出。

## **3.2 WebDAV 协议与 Zotero 兼容性规范（最易踩坑）**

* **路径隔离与 Prefix 对齐**：  
  * 每个用户的数据物理隔离在 {DATA\_DIR}/{username}/ 下，Zotero 客户端会自动访问其下的 /zotero/ 目录。  
  * 从已鉴权账号记录打开专属 `os.Root`。上传、下载、目录枚举、删除及阅读器统一通过根句柄和相对路径操作。临时目录由服务创建，DAV 无权枚举、读取或写入。部署在 Linux 本地文件系统上。
  * 为当前用户配置独立的 WebDAV 处理器视图和 `/dav/{username}` Prefix，核对 PROPFIND 返回的 href。
* **鉴权一致性**：  
  * /dav/:username/\* 仅接受 HTTP Basic Auth；不仅要校验账密正确，还必须强制校验 Basic Auth 里的用户名与 URL 路径中的 :username 完全一致，防止越权访问他人目录。  
  * 网站密码与 DAV 密码分别用 bcrypt 保存。管理员使用部署密钥首次登录，通过受认证接口签发服务端安全随机生成的专用密码，仅在本次 HTTPS 响应中显示。签发前拒绝 DAV 登录，重置成功后旧密码立即失效。密码不得出现在 stdout、请求日志或构建产物中。
* **PUT 提交与配额**
  * 单实例 QuotaManager 用短时互斥操作同时检查和预留用户逻辑配额与全局物理容量。相同目标上的 PUT 和 DELETE 串行，目录删除与其子项写入也需协调。QuotaManager 的全局互斥锁仅保护预留和结算；目标路径的写入协调覆盖整个上传周期。
  * 用户侧按已提交用量加上所有上传的正净增量预留检查上限。单个目标预留 `max(0, 新长度 − 旧长度)`，提交时按实际有符号差额更新用量。缩小文件释放的空间在提交后才可供其他请求使用。
  * 全局侧按字节配置 200 GB 数据盘预算和安全余量。旧文件一直计入已占空间，新临时文件按全量预留。同步检查文件系统实际可用空间，扣除其他请求已承诺但尚未写入的字节，避免重复扣除已落盘的临时文件。定长上传开始前预留，未知长度在写每块数据前增量预留。超额或磁盘空间不足返回 507。
  * PUT 在同盘服务私有暂存区独占创建临时文件，读至正常 EOF，检查定长请求的字节数、请求取消及写入错误。依次检查文件 Sync 和 Close 的结果，全部成功才调用 Root.Rename 替换目标，随后同步受影响的目录并记录配额。文件 Close 仅负责关闭。提交前失败只清理本请求的临时文件，所有退出路径释放预留。自定义 PUT 保留适用的 HTTP 条件请求及创建、覆盖响应语义。
  * 文件替换与 SQLite 记账间若发生故障，以已提交文件为准，暂停受影响写入直至对账完成。启动时在接收请求前清理服务专属暂存区残留并全量对账。日常扫描与写入协调，避免以旧扫描结果覆盖新账。
* **Zotero 文件原样保护**：  
  * Zotero 上传的 XXXXXXXX.zip、XXXXXXXX.prop 与 lastsync.txt 只能由客户端读写修改，服务端按原样保存同步内容。
  * 必须完整放行并正确处理 OPTIONS、PROPFIND（Depth: 0 与 Depth: 1）、MKCOL、HEAD、GET、PUT、DELETE 方法。缺省 Depth 按 0 处理，无限深度返回 403。

## **3.3 REST API 与前端 TypeScript 开发规范**

* **API 契约规范**：  
  * 所有管理接口统一挂载在 /api/v1/ 下，遵循 RESTful 命名（如 GET /api/v1/stats/overview、POST /api/v1/users、POST /api/v1/users/:id/reset-dav-password）。  
  * 统一响应结构：成功返回 {"code": 0, "message": "ok", "data": {...}}；失败返回非零业务码与清晰中文提示 {"code": 40001, "message": "配额不能小于当前已用空间", "data": null}。  
  * 分页统一采用 query 参数 page（默认 1）、page\_size（默认 20，最大 100），响应 data 包含 total、page、page\_size、items。  
  * 所有时间戳字段统一使用 RFC3339（UTC）格式，前端按本地时区渲染。  
* **前端工程规范**：  
  * TypeScript 开启 strict: true，禁止使用 any 与未处理的 Promise。  
  * 所有请求统一通过 src/api/client.ts 发起，集中处理 401 登录失效跳转与全局错误提示。  
  * 删除账号和重置 DAV 密码须二次确认，明确影响范围。孤儿报告首版只读。

## **3.4 数据库 Schema 与迁移规范**

* 数据库结构变更严禁在业务代码里临时执行 ALTER TABLE，必须按顺序编写 migrations/001\_init.sql、002\_xxx.sql，并在应用启动时通过版本表 schema\_migrations 自动执行未运行的迁移脚本。  
* 核心表字段定义：

```sql
-- 1. users 表：用户、独立密码与配额
CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT NOT NULL UNIQUE,
    role TEXT NOT NULL DEFAULT 'user',           -- 'admin' | 'user'
    web_password_hash TEXT NOT NULL,
    dav_password_hash TEXT,                     -- NULL 表示尚未签发，拒绝 DAV 登录
    quota_bytes INTEGER NOT NULL,                -- 个人配额上限（字节）
    used_bytes INTEGER NOT NULL DEFAULT 0,       -- 当前已用空间缓存
    zotero_user_id TEXT DEFAULT '',              -- Phase 3 可选
    zotero_api_key_enc TEXT DEFAULT '',          -- Phase 3 AES-256-GCM 加密存储
    is_active INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- 2. sync_logs 表：WebDAV 同步审计日志
CREATE TABLE sync_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    method TEXT NOT NULL,                        -- PUT / GET / DELETE / PROPFIND / MKCOL
    path TEXT NOT NULL,
    file_size INTEGER NOT NULL DEFAULT 0,
    status_code INTEGER NOT NULL,
    aborted INTEGER CHECK(aborted IN (0, 1)),    -- 1 为服务端观察到的传输中断，迁移前的记录为 NULL
    latency_ms INTEGER NOT NULL DEFAULT 0,
    client_ip TEXT NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_sync_logs_user_time ON sync_logs(user_id, created_at DESC);
CREATE INDEX idx_sync_logs_status_time ON sync_logs(status_code, created_at DESC);
CREATE INDEX idx_sync_logs_created_time ON sync_logs(created_at);

-- 3. zotero_items_cache 表（Phase 3）：本地元数据缓存，将 ItemKey 映射到论文标题
CREATE TABLE zotero_items_cache (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    item_key TEXT NOT NULL,                      -- 8 位 Zotero 附件/条目 Key
    parent_key TEXT DEFAULT '',
    title TEXT NOT NULL,
    authors TEXT DEFAULT '',
    year TEXT DEFAULT '',
    filename TEXT DEFAULT '',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, item_key)
);
```

## **3.5 日志、安全与测试规范**

* **同步日志保留**：启动时以及运行期间分批清理早于 30 天的记录，并将日志清理到最近 25 万条的范围内。停机在关闭 SQLite 前等待在途请求的审计尝试完成。
* **结构化日志**：全项目统一使用 log/slog 输出 JSON 到 stdout，每条请求日志包含 request\_id、user、method、path、status、bytes、latency\_ms。严禁打印明文密码、Authorization 请求头、JWT Token 或 Zotero API Key。  
* **安全防线**：  
  * Web 端鉴权优先使用 HttpOnly \+ Secure \+ SameSite=Strict Cookie 存储 JWT。  
  * /dav/\* 与 /api/v1/auth/login 启用基于 IP 的令牌桶限流（例如连续 10 次 401 锁定 15 分钟），配合宿主机 Fail2ban 抵御公网扫描器爆破。  
  * 反向代理 Caddy 强制开启 HTTPS，并放宽单文件上传限制（500MB）与读写超时（如 10 分钟）。  
* **自动化测试与冒烟规范**：  
  * 必须覆盖的 Go 单元测试与集成测试：路径穿越拦截测试、Basic Auth 跨用户越权测试、PUT 配额超限（含定长与 chunked）返回 507 测试、WebDAV 全方法（MKCOL/PUT/PROPFIND/GET/DELETE）集成测试。  
  * 在 Makefile 中提供 make test 与 make smoke（使用 curl 模拟 Zotero 验证服务器与上传下载全流程），每次发版前必须全绿通过。

## **3.6 Git 与 Vibe Coding 协作规范**

* **Commit 规范**：严格遵循 Conventional Commits（feat: / fix: / docs: / refactor: / test: / chore:）。  
* **AI 辅助开发节奏规范**：  
  * 1. 根目录 AGENTS.md 明确本项目子代理仅允许使用 `gpt-6.2-sol`。第五节模板同步维护工程约束。
  * 2\. 严格按“单模块小步推进”原则：每次只让 AI 完成一个明确闭环（如“仅实现数据库迁移与 repository”或“仅实现 WebDAV 鉴权与配额中间件”），完成后立刻跑 go test ./... 并 git commit，再进入下一步。  
  * 3\. 接口先行：前后端联调前先锁定 DTO 类型与接口路径，避免 AI 前后端字段名写岔。

# **四、详细分阶段实施里程碑与验收标准**

## **Phase 1：WebDAV 核心、镜像交付与恢复演练**

首个交付先验证 Go 健康接口、Docker 镜像、Caddy 和 CI 发布。完成后再接入 DAV 用户、目录隔离和 PUT 提交。WebDAV 的第一批验收用例优先验证覆盖上传中断保住原附件，以及两个用户并发申请剩余全局空间。

部署参考 zotero-webdav-server 的配置注入、持久卷与 Zotero 路径组织。项目由 Caddy 反向代理到 Go，鉴权和所有 DAV 写入统一由 Go 处理。[参考 Compose](https://github.com/rlan/zotero-webdav-server/blob/main/docker-compose.yml)

SFTPGo 可作为「打开写入文件前先做权限和配额检查」这一顺序的参考。其 v2.7.6 在本地原子覆盖路径中先移动旧文件，再以截断模式打开暂存路径，无法保证旧文件在提交前一直留在原路径；本项目的旧文件须保留到新文件提交，且在途上传须共用全局磁盘预留。它依赖的 WebDAV 处理器对成功的 PUT 统一返回 201，也不把上传配额不足映射为 507，因此本项目的 201/204 与 507 由自己的处理器实现。[参考 WebDAV 覆盖上传](https://github.com/drakkan/sftpgo/blob/v2.7.6/internal/webdavd/handler.go)

* **任务清单**：  
  1. 初始化仓库、迁移和管理员账号。提供最小登录、签发及重置 DAV 密码接口，Phase 1 可用受认证的 API 完成首次配置，Phase 2 再提供页面。
  2. 完成 §3.2 的文件隔离、方法分派、上传提交、并发预留、启动恢复，以及同步日志。实现健康检查和优雅停机。
  3. 实现 §1.4 发布包、非 root 多阶段镜像、Compose 健康检查、Caddy 配置和冒烟脚本。
  4. 在首批真实附件入库前完成备份与恢复演练。进入维护模式，暂停修改附件、账号及密钥的操作并排空在途写入，在同一维护窗口用 `VACUUM INTO` 写入新的快照文件，复制已提交附件和对应密钥材料。备份集加密保存到数据盘之外，解密凭据独立保管。核对数据库完整性及附件哈希清单，完整后才标记为可恢复。

| 验收场景 | 通过条件 |
| --- | --- |
| 客户端互通 | 桌面、iOS、Android 原生客户端在个人库分别验证同一个 HTTPS WebDAV 地址，记录客户端版本。桌面上传至少 50 MB 的 PDF，移动端下载后核对 SHA-256。参见 [Zotero 移动端配置说明](https://forums.zotero.org/discussion/125242/how-to-setup-webdav-server-on-ios-or-in-webbrowser)。 |
| 孤儿清理列表 | 对 `/dav/<用户名>/zotero/` 发出 `Depth: 1` PROPFIND。对响应 `href` 解码后，每条均保留请求的路径前缀，附件名可由客户端截取。由 `TestZoteroOrphanPurgeListing` 验证。 |
| 覆盖与超额 | 上传中断、chunked 超额或模拟写入失败后，原 ZIP 的 SHA-256、文件标识（Linux inode）和 mtime 不变。配额拒绝返回 507，较大文件覆盖为较小文件后用量正确。 |
| 并发与隔离 | 按下方控制组验证定长与 chunked 的全局预留。同一目标竞争写入只出现完整版本。相似用户名与跨根符号链接均无法跨账号访问。 |
| 重启 | 分别在替换前、替换后记账前终止测试实例。重启后只存在对应的完整旧版或新版、暂存区为空、配额等于实际已提交字节。 |
| 部署与恢复 | 空云主机用发行包拉取镜像后健康检查通过。另用空数据卷恢复备份，通过账号鉴权，从 Zotero 下载并核对 PDF 哈希；启用元数据加密后同时验证密钥可用。 |
| 自动化 | `go test ./...` 和 `make smoke` 通过。密码签发、重置及失败请求的日志均无明文。 |

并发测试将剩余总预算设为 10 MiB，磁盘安全余量设为 0，两账号配额至少各为 16 MiB。磁盘安全余量可配置。用实际暂存字节更新模拟磁盘剩余量，验证已落盘部分只扣一次：

- 定长上传。A 声明 `Content-Length: 8388608`，写入 3 MiB 后暂停。B 尝试上传 8 MiB 或 3 MiB 均返回 507，另起 1 MiB 上传必须成功。
- Chunked 上传。A 不声明长度，写入至少 8 MiB 后暂停，再执行相同的 B 控制组。
- A 中止后，临时文件清除，B 可以上传 8 MiB。A 完成后，8 MiB 从预留转为已提交用量。若 B 已提交 1 MiB，剩余 1 MiB 可用。删除 A 的 8 MiB 后，再验证 B 可上传 8 MiB。

## **Phase 2：Web 管理后台与 200G 空间仪表盘（预计 Day 2–3）**

* **任务清单**：  
  * 1\. 后端实现 /api/v1/auth/\*、/api/v1/stats/overview、/api/v1/users/\*、/api/v1/logs 接口及每日磁盘空间对账定时任务。  
  * 2\. 前端实现登录页、200G 空间监控仪表盘（总盘占用、各用户进度条、最近同步记录与 4xx/5xx 异常告警）。  
  * 3\. 前端实现多用户管理（创建/禁用、调整配额、一键重置高强度 WebDAV 密码）与“Zotero 配置向导”卡片（自动拼接专属 URL，一键复制）。  
  * 4. 发布端构建 React 静态资源，通过 go:embed 内嵌入应用镜像，沿用 app 与 caddy 两个服务。
* **验收标准**：通过网页开新子账号并设限 50MB，用该账号在 Zotero 同步测试；仪表盘用量、日志列表与 507 异常记录实时准确。

## **Phase 3：原提案与范围变更**

| 原提案 | 核对结果 |
| --- | --- |
| 阅读端点、ZIP 内 PDF 顺序输出、PDF.js 预览和大文件跳页验收 | 因公网带宽限制已取消 |
| 服务端加密保存 Zotero API Key、增量同步父条目题名和作者、关联附件 | 尚未实现 |
| 按元数据版本比对生成只读孤儿附件报告 | 尚未实现 |

独立监控系统可结合请求日志和运行检查展示流量回放、重试结果和告警。

# **五、可直接复制到仓库的 .cursorrules 规范模板**

```
# Project: Zotero Self-Hosted Sync Web (200G)
# Stack: Go 1.25+ (Gin, golang.org/x/net/webdav, modernc.org/sqlite) + React (TypeScript, Vite, Tailwind CSS) + Caddy 2

## Mandatory Architecture Rules
1. Follow strict one-way dependencies in backend: handler/webdav -> service -> repository -> sqlite. Never write SQL in handlers.
2. Use pure Go SQLite driver `modernc.org/sqlite` (no CGO). Always enable WAL mode, `busy_timeout=5000`, `foreign_keys=ON`, and limit writer pool `SetMaxOpenConns(1)`.
3. Never hardcode secrets, paths, or quotas. Load all config from environment variables via `internal/config`.

## WebDAV & Security Rules
4. Route WebDAV strictly at `/dav/:username/*`. Verify Basic Auth username equals URL `:username`. Set `webdav.Handler.Prefix` to `/dav/{username}`.
5. Confine every file operation to the authenticated user's os.Root. Keep staging private on the same filesystem. Commit PUT explicitly with Root.Rename after clean EOF, length checks, Sync and Close.
6. Reserve positive logical growth per user and full staging space globally. Coordinate PUT/DELETE, release reservations on every exit, reconcile before readiness and return 507 on insufficient space.
7. Never load uploaded/downloaded files into memory (`io.ReadAll` is forbidden for file bodies). Always stream via `io.Copy`.
8. Never log plain passwords, Authorization headers, JWT tokens, or Zotero API keys. Use `log/slog` JSON structured logging.

## API, Frontend & Testing Rules
9. All REST APIs live under `/api/v1/` and return `{"code": number, "message": string, "data": any}`. Timestamps must be RFC3339 UTC.
10. Frontend TypeScript must keep `strict: true` with zero `any`.
11. Every new backend feature must include Go unit/httptest tests covering edge cases (auth mismatch, path traversal, 507 quota). Run `go test ./...` before finishing any task.
12. Only gpt-6.2-sol may be used for project subagents.
13. Ship digest-pinned app and caddy images. Production Compose pulls images. Complete backup and restore verification before admitting real attachments.
```

# **六、Phase 1 详细启动 Prompt（可直接粘贴给 AI 编程工具）**

```
依据 AGENTS.md、本计划 §1.4、§3.2 和 Phase 1 验收表，只实现后端 WebDAV 核心和 Docker 交付。项目子代理如启用，仅允许 gpt-6.2-sol。
1. 使用 Go 1.25+、Gin、x/net/webdav、modernc.org/sqlite 和 bcrypt。实现迁移、配置、健康检查、优雅停机和同步审计。
2. 用部署密钥初始化管理员；实现最小认证及一次性展示的 DAV 密码签发与重置接口，初始 DAV 禁用，所有日志脱敏。
3. 实现每用户 os.Root 的 WebDAV 文件系统。PUT 自行接管：按 §3.2 并发预留、同盘暂存、完整性检查、Sync/Close、Root.Rename、目录同步及记账。恢复时先清暂存再对账。其余六种 DAV 方法遵守 §3.2。
4. 交付多阶段 Dockerfile、生产 docker-compose.yml、Caddyfile、配置示例及构建/推送说明。Caddy 代理 app:8080，app 监听 :8080；生产 Compose 引用镜像摘要。提供 500 MB 请求体限制、适合大文件的超时和可选 DNS-01 配置说明。
5. 提供维护模式、VACUUM INTO 备份及空卷恢复流程，涵盖附件、数据库、密钥和哈希清单。
6. 实现并运行 go test ./... 和 make smoke，按 Phase 1 表列出自动化结果、客户端实测及恢复结果；未取得的真机或云端结果单独标记。
```


# self-sync-webdav · 后端 API 接口契约

本文是前后端分离开发的**唯一接口事实来源**。所有字段名、类型、状态码与错误码均从 `backend/` 源码与真实 HTTP 请求中核对得出，可直接据此实现前端。

页面、布局与交互验收见[响应式前端设计](FRONTEND.md)。部署入口见[项目首页](../README.md)。

对应实现包：`internal/auth`（会话）、`internal/self`（自助）、`internal/registration`（注册、找回与邀请码）、`internal/admin`（管理）、`internal/httpx`（信封）。

---

## 一、通用约定

### 1.1 响应信封

下表所列 REST 接口的业务响应使用 JSON 信封。未知路径、方法不匹配及反向代理自身的错误可能返回非 JSON；前端应先检查响应类型。信封格式为：

```json
{ "code": 0, "message": "ok", "data": { } }
```

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `code` | `number` | 成功恒为 `0`；失败等于 HTTP 状态码，业务错误例外（见 1.2） |
| `message` | `string` | 成功为 `"ok"`，失败为可直接展示的中文提示 |
| `data` | `object \| null` | 业务数据，失败时通常为 `null` |

> **成功一律 `code === 0`**：`httpx.Reply` 把整个 2xx 范围映射为 `0`，因此 `POST`（201）、附件清理 `DELETE`（200）与 `GET`（200）的成功响应信封完全一致。
>
> ```
> POST /api/v1/users  → HTTP 201  {"code":0,"message":"ok","data":{...}}
> PATCH /api/v1/users/2 → HTTP 200 {"code":0,"message":"ok","data":{...}}
> ```
>
> 前端可以统一用 `if (envelope.code !== 0) throw`。HTTP 状态码仍保留真实语义（本 API 创建账号返回 201，附件清理返回 200），需要区分时读 `response.status`。

### 1.2 业务错误码

```ts
export const CodeQuotaBelowUsage = 40001; // 配额小于当前已用空间
```

目前仅此一个业务码与 HTTP 状态不一致：HTTP `409` + `code: 40001`。实测：

```json
{ "code": 40001, "message": "配额不能小于当前已用空间", "data": null }
```

### 1.3 认证与传输

* **会话 Cookie**：`__Host-zotero-session`。登录成功由服务端 `Set-Cookie` 下发，属性为 `HttpOnly; Secure; SameSite=Strict; Path=/`，有效期 **8 小时**。前端**不需要也不应该**读写它，浏览器自动携带。
* **必须 HTTPS**：除 `health` / `ready` 外，所有 `/api/v1/*` 在非 HTTPS 下返回 `403 {"code":403,"message":"账号操作需要 HTTPS","data":null}`。判断依据为 `r.TLS != nil` 或可信代理下的 `X-Forwarded-Proto: https`。
* **CSRF**：`http.NewCrossOriginProtection()` 覆盖除公开探针外的 REST 接口。跨站发起的写请求返回 `403 {"code":403,"message":"跨站请求被拒绝","data":null}`。前端只要同源调用即可，无需额外带头。
* **缓存**：所有响应带 `Cache-Control: no-store`。
* **请求体**：需要 JSON 的接口，其请求体上限 **4096 字节**，且**拒绝未知字段**（`DisallowUnknownFields`）与**尾部多余内容**。前端多传或拼错字段名会直接 `400 请求参数无效`。

### 1.3.1 认证相关的通用错误

下列消息会在多个接口出现，前端可统一处理，不必逐接口判断：

| HTTP | message | 含义与处理 |
| :-- | :--- | :--- |
| 401 | `请先登录` | 没有携带会话 Cookie。跳转登录页 |
| 401 | `请重新登录` | Cookie 存在但会话已过期、已登出，或账号被停用。清本地状态并跳转登录页 |
| 403 | `需要管理员权限` | 已登录但角色为 `user`。隐藏管理员入口，不要提示错误 |
| 503 | `账号服务暂不可用` | SQLite 读取失败。可重试 |
| 503 | `登录会话暂不可用` | 登录时写入会话失败。可重试 |

> `401` 的两种 message 都意味着「需要重新登录」，差别只在本地是否有过期 Cookie，前端处理方式可以相同。

### 1.4 限流响应

触发限流返回 `429`（或密码校验容量耗尽时的 `503`），均带 `Retry-After`（单位：**秒**，整数）：

```json
{ "code": 429, "message": "登录请求过多，请稍后重试", "data": null }
```

前端应读取该头做倒计时，而非硬编码等待时间。

### 1.5 时间格式

`created_at` / `updated_at` / 日志时间均为 **RFC3339 UTC**，例如 `2026-11-29T08:30:09Z`。前端需转本地时区展示。

---

## 二、接口总览（共 30 个）

| # | 方法 | 路径 | 权限 | 成功码 |
| :-- | :--- | :--- | :--- | :--- |
| 1 | GET | `/api/v1/health` | 公开 | 200 |
| 2 | GET | `/api/v1/ready` | 公开 | 200 / 503 |
| 3 | POST | `/api/v1/auth/login` | 公开 | 200 |
| 4 | POST | `/api/v1/auth/logout` | 公开（幂等） | 200 |
| 5 | GET | `/api/v1/me` | 登录 | 200 |
| 6 | POST | `/api/v1/me/dav-password` | 登录 | 200 |
| 7 | GET | `/api/v1/stats/overview` | 管理员 | 200 |
| 8 | GET | `/api/v1/users` | 管理员 | 200 |
| 9 | POST | `/api/v1/users` | 管理员 | **201** |
| 10 | PATCH | `/api/v1/users/{id}` | 管理员 | 200 |
| 11 | POST | `/api/v1/users/{id}/issue-dav-password` | 管理员 | 200 |
| 12 | POST | `/api/v1/users/{id}/reset-dav-password` | 管理员 | 200 |
| 13 | POST | `/api/v1/users/{id}/reset-web-password` | 管理员 | 200 |
| 14 | DELETE | `/api/v1/users/{id}/attachments` | 管理员 | 200 |
| 15 | GET | `/api/v1/logs` | 管理员 | 200 |
| 16 | POST | `/api/v1/backup` | 管理员 | 200 |
| 17 | GET | `/api/v1/maintenance` | 管理员 | 200 |
| 18 | POST | `/api/v1/maintenance/{action}` | 管理员 | 200 |
| 19 | GET | `/api/v1/auth/registration` | 公开 | 200 |
| 20 | POST | `/api/v1/auth/registration/code` | 公开 | 200 |
| 21 | POST | `/api/v1/auth/register` | 公开 | 201 |
| 22 | GET | `/api/v1/admin/registration` | 管理员 | 200 |
| 23 | PATCH | `/api/v1/admin/registration` | 管理员 | 200 |
| 24 | POST | `/api/v1/admin/registration/invites` | 管理员 | 201 |
| 25 | DELETE | `/api/v1/admin/registration/invites/{id}` | 管理员 | 200 |
| 26 | POST | `/api/v1/auth/password-reset/code` | 公开 | 200 |
| 27 | POST | `/api/v1/auth/password-reset` | 公开 | 200 |
| 28 | POST | `/api/v1/me/quota-requests` | 登录 | 201 |
| 29 | GET | `/api/v1/admin/quota-requests` | 管理员 | 200 |
| 30 | POST | `/api/v1/admin/quota-requests/{id}` | 管理员 | 200 |

个人提交 `{target_bytes, reason}`。目标为扩容后的总字节数，必须超过当前配额，每个账号同时限一条待处理申请。管理端读取待处理列表，提交 `{status, granted_bytes, note}`。批准取 `approved` 和新的总配额，驳回取 `rejected`、零额度和必填原因。重复提交、重复审批或额度冲突返回 409。

`GET /api/v1/me` 的 `quota_request` 为自己的最近申请，`last_transfer` 为保留期内最近成功 ZIP 传输的 `{method, bytes, time}`，缺少记录时均返回 null。总览的 `pending_quota_requests` 为待审批数量。

权限失败：未登录 `401`，已登录但非管理员 `403 {"code":403,"message":"需要管理员权限","data":null}`。

### 注册接口

| 路径与方法 | 请求与结果 |
| :--- | :--- |
| GET `/api/v1/auth/registration` | 返回 `{enabled, invite_required}`。是否开放由 SMTP 配置决定。 |
| POST `/api/v1/auth/registration/code` | 传入 `{email, invite_code?}`，成功返回 `{retry_after_seconds: 60}`。 |
| POST `/api/v1/auth/register` | 传入 `{email, code, username, password, invite_code?}`。成功返回 201，随后可通过登录接口建立会话。 |
| POST `/api/v1/auth/password-reset/code` | 传入 `{email}`，返回统一的重发等待时间。仅向已绑定该邮箱的活跃账号发送重置验证码。 |
| POST `/api/v1/auth/password-reset` | 传入 `{email, code, password}`，更新网页密码并撤销该用户的网页会话。重置码与注册码独立，10 分钟内有效，最多尝试 5 次。 |
| GET `/api/v1/admin/registration` | 返回 `{enabled, invite_required, invites: [{id, expires_at}]}`。列表仅包含未使用且未过期的邀请码。 |
| PATCH `/api/v1/admin/registration` | 传入 `{invite_required: boolean}`，返回 `{enabled, invite_required}`。 |
| POST `/api/v1/admin/registration/invites` | 无请求体，返回 `{id, expires_at, code}`。邀请码明文仅在本次响应返回。 |
| DELETE `/api/v1/admin/registration/invites/{id}` | 撤销邀请码，返回 `data: null`。 |

注册角色和配额由服务端设置。默认要求邀请码。在选填模式下，填写的邀请码仍会被校验并在注册成功时核销。邮箱验证码为 6 位数字，作为字符串传递，10 分钟内有效。用户名或邮箱冲突返回 409，请求过频返回 429 并携带 `Retry-After`，邮件服务不可用或维护期间返回 503。

发送验证码和提交注册时，邮箱域名统一转为小写，`@` 前的部分保留大小写。邀请码校验通过后才会扣减错误验证码的尝试次数。若发信被全局限流，请按响应中的 `Retry-After` 重试，该邮箱不会因此开始 60 秒重发冷却。

---

## 三、公开接口

### 3.1 `GET /api/v1/health`

存活探针。**不检查存储状态**，只要进程响应即 200。

```json
{ "code": 0, "message": "ok", "data": { "status": "ok" } }
```

### 3.2 `GET /api/v1/ready`

就绪探针。手动维护和备份期间，读服务仍可用，探针仍可返回 200。启动对账、清理暂存期间或存储需重新对账时返回 **503**。

| HTTP | `code` | `data.status` | 含义 |
| :-- | :-- | :--- | :--- |
| 200 | 0 | `ok` | 可服务 |
| 503 | 503 | `initializing` | 启动初始化中，此时除 health 外的其他请求也会收到这个响应 |
| 503 | 503 | `recovery_required` | 记账故障，需重启对账 |

```json
{ "code": 503, "message": "initializing", "data": { "status": "initializing" } }
```

### 3.3 `POST /api/v1/auth/login`

**请求**

```json
{ "username": "admin", "password": "至少一个字符" }
```

> 该结构体**无 json tag**，字段名**大小写不敏感**。`"username"` 与 `"Username"` 实测均可。建议统一用小写。

**成功 200**

```json
{ "code": 0, "message": "ok", "data": { "user_id": 1 } }
```

同时 `Set-Cookie: __Host-zotero-session=<token>; HttpOnly; Secure; SameSite=Strict; Path=/`。

**错误**

| HTTP | message | 触发条件 |
| :-- | :--- | :--- |
| 400 | `登录参数无效` | JSON 非法 / `password` 为空 / 超过 72 字节 |
| 401 | `用户名或密码有误` | 账号不存在、无网页密码、密码错误（三者刻意不区分） |
| 403 | `账号操作需要 HTTPS` | 连接未使用 TLS，且没有来自受信代理的 HTTPS 标记。**这是传输层拒绝，与权限无关** |
| 429 | `登录请求过多，请稍后重试` | 登录限流（突发 10 次，每 15 秒补 1 次） |
| 503 | `密码校验暂不可用，请稍后重试` | bcrypt 并发槽位耗尽，带 `Retry-After: 1` |

> 登录、登出和受保护接口在处理前检查 HTTPS。直接连接时使用 TLS；通过 Caddy 部署时，只有启用 `TRUST_CADDY_PROXY=true` 才会采信代理设置的 `X-Forwarded-Proto: https`。

### 3.4 `POST /api/v1/auth/logout`

无需请求体。**幂等**：无有效会话时仍返回 200，便于客户端从过期 Cookie 中恢复。

```json
{ "code": 0, "message": "ok", "data": null }
```

响应会 `Set-Cookie` 清除会话（`MaxAge: -1`）。

**错误**

| HTTP | message | 触发条件 |
| :-- | :--- | :--- |
| 403 | `账号操作需要 HTTPS` | 同 §3.3，传输层拒绝 |
| 503 | `登出失败` | 删除服务端会话时数据库出错。此时 Cookie 不会被清除 |

---

## 四、普通用户接口（需登录）

### 4.1 `GET /api/v1/me`

**成功 200**

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "id": 1,
    "username": "admin",
    "role": "admin",
    "quota_bytes": 67108864,
    "used_bytes": 0,
    "remaining_bytes": 67108864,
    "has_web_login": true,
    "has_dav_password": false,
    "sessions": 1,
    "dav_url": "/dav/admin/"
  }
}
```

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `id` | `number` | 账号 ID |
| `username` | `string` | 用户名 |
| `role` | `"admin" \| "user"` | 角色 |
| `quota_bytes` | `number` | 实际上传检查所用的配额（取存储快照，反映运行期改动） |
| `used_bytes` | `number` | 已提交附件字节数 |
| `remaining_bytes` | `number` | `quota - used`，**下界截断为 0**，不会为负 |
| `has_web_login` | `boolean` | 是否已设置网页登录密码 |
| `has_dav_password` | `boolean` | 是否已签发 DAV 密码 |
| `sessions` | `number` | 当前账号活跃会话数（用于「N 台设备在线」） |
| `dav_url` | `string` | **相对路径**，如 `/dav/用户名/`。前端需拼 `location.origin`。**不含 `zotero/`**，客户端自行追加 |

**错误**：`401 请先登录` / `503 账号读取失败` / `503 会话读取失败`。

> 前端注意：`dav_url` 是相对路径，完整地址应为 `window.location.origin + data.dav_url`。

> **存储快照未命中时的边界**：`quota_bytes` / `used_bytes` / `remaining_bytes` 优先取自存储内存快照。若该账号尚未出现在快照中（刚创建、存储初始化期间），`used_bytes` 为 `0`，`quota_bytes` 退回数据库行值，`remaining_bytes` 等于该配额。前端无需特殊处理，但应理解此时用量尚未开始统计。

### 4.2 `POST /api/v1/me/dav-password`

自助签发或重置自己的 DAV 密码。无需请求体。服务端会**先尝试替换、失败则签发**，因此可同时覆盖「首次签发」与「重置」两种状态。

**成功 200**

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "dav_password": "Z7YEGXFT9K4EMQ5R",
    "dav_url": "/dav/admin/"
  }
}
```

> `dav_password` 为 **16 位大写字母与数字（字符集 `ABCDEFGHJKMNPQRSTUVWXYZ23456789`）**的随机串，**仅在本次响应返回一次**，服务端只存 bcrypt 哈希。关闭弹窗后无法再取回。

**错误**

| HTTP | message |
| :-- | :--- |
| 401 | `请先登录` |
| 503 | `维护中，暂时不接受凭据变更`（带 `Retry-After: 30`） |
| 503 | `密码校验暂不可用，请稍后重试`（带 `Retry-After: 1`） |
| 503 | `凭据服务未就绪` / `密码生成失败` / `密码保存失败` |

---

## 五、管理员接口

### 5.1 `GET /api/v1/stats/overview`

全局存储总览。

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "total_quota_bytes": 200000000000,
    "used_bytes": 5242880,
    "reserved_bytes": 0,
    "remaining_budget_bytes": 199994757120,
    "accounts": [
      { "username": "admin", "quota_bytes": 200000000000, "used_bytes": 0 },
      { "username": "alice", "quota_bytes": 10737418240, "used_bytes": 5242880 }
    ]
  }
}
```

| 字段 | 说明 |
| :--- | :--- |
| `used_bytes` | 已提交附件总量 |
| `reserved_bytes` | **在途上传预留**（含尚未落盘的承诺字节） |
| `remaining_budget_bytes` | `total - used - reserved`，三段式进度条的第三段 |
| `accounts[]` | 按用户名升序 |

> `remaining_budget_bytes` 最低为 0。通常三段之和等于总预算；若磁盘对账发现已用量超过总预算，前端应展示超额并将进度条宽度限制在 100%。

存储用量服务未就绪时返回 `503 存储未就绪`。

### 5.2 `GET /api/v1/users`

全部账号，**含已停用**。

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "users": [
      {
        "id": 2,
        "username": "alice",
        "role": "user",
        "quota_bytes": 67108864,
        "used_bytes": 0,
        "remaining_bytes": 67108864,
        "is_active": true,
        "has_web_login": false,
        "has_dav_password": true,
        "sessions": 0,
        "created_at": "2026-11-29T08:30:09Z",
        "updated_at": "2026-11-29T08:30:09Z"
      }
    ]
  }
}
```

> `quota_bytes` 取存储快照中的**有效配额**（运行期调整后立即反映），与 `overview` 使用同一数据源。快照未命中时返回数据库配额，`used_bytes` 为 0，`remaining_bytes` 等于配额。

**错误**：`503 账号读取失败` / `503 会话读取失败` / `503 存储未就绪`。

### 5.3 `POST /api/v1/users`

**请求**

```json
{
  "username": "alice",
  "role": "user",
  "quota_bytes": 10737418240,
  "web_password": ""
}
```

| 字段 | 必填 | 约束 |
| :--- | :--- | :--- |
| `username` | 是 | 正则 `^[a-z0-9][a-z0-9_-]{0,63}$`，且须通过存储层 `ValidName`（不能含 `/ \ :`、不能以 `.` 或空格结尾） |
| `role` | 否 | 缺省 `"user"`，仅接受 `"user"` / `"admin"` |
| `quota_bytes` | 是 | **正整数**（指针类型，缺失或 ≤0 均拒绝） |
| `web_password` | 否 | 留空 = 纯 WebDAV 账号（不可网页登录）。非空须 **12–72 字节** |

**成功 201**（信封 `code` 仍为 `0`，HTTP 状态码表示新建）

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "id": 4,
    "username": "probe1",
    "role": "user",
    "quota_bytes": 1048576,
    "has_web_login": false
  }
}
```

> 创建响应只包含示例中的五个字段，可使用 §7 的 `CreatedUser`。

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `请求参数无效` |
| 400 | `账号名需为小写字母或数字开头，可含下划线与连字符，最长 64 字节` |
| 400 | `角色只能是 user 或 admin` |
| 400 | `配额必须是正整数` |
| 400 | `网页密码需为 12 到 72 字节` |
| 409 | `账号名已被使用` |
| 409 | `账号目录已存在` |
| 503 | `密码生成失败` / `密码校验暂不可用，请稍后重试`（后者带 `Retry-After: 1`） |
| 503 | `存储未就绪` / `账号创建失败` / `账号目录创建失败` |
| 503 | `维护中，暂时不接受写入`（带 `Retry-After: 30`） |
| 503 | `账号创建失败且回滚未完成，请人工检查`（目录创建失败且行回滚也失败，需人工介入） |

### 5.4 `PATCH /api/v1/users/{id}`

局部更新，两个字段至少给一个。

```json
{ "quota_bytes": 21474836480, "is_active": true }
```

| 字段 | 说明 |
| :--- | :--- |
| `quota_bytes` | 正整数；**不得小于当前已用空间** |
| `is_active` | `false` 停用（踢掉会话 + 立即拒绝 DAV）；不能停用最后一个启用中的管理员 |

**成功 200**

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "id": 2,
    "username": "alice",
    "role": "user",
    "quota_bytes": 2097152,
    "is_active": true
  }
}
```

**错误**

| HTTP | `code` | message |
| :-- | :-- | :--- |
| 400 | 400 | `用户编号无效` / `请求参数无效` / `没有需要更新的字段` / `配额必须是正整数` |
| 404 | 404 | `账号不存在` |
| 409 | **40001** | `配额不能小于当前已用空间` |
| 409 | 409 | `不能停用最后一个启用中的管理员` |
| 503 | 503 | `账号读取失败` / `存储未就绪` / `账号更新失败` / `维护中，暂时不接受写入` |

> 两个字段在同一事务内提交。若同时改配额并停用、且停用被拒，配额也不会生效。

### 5.5 `POST /api/v1/users/{id}/issue-dav-password`

为**尚未签发**密码的账号首次生成。无请求体。

**成功 200**

```json
{ "code": 0, "message": "ok", "data": { "dav_password": "Z7YE..." } }
```

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `用户编号无效` |
| 404 | `账号不存在或已停用` |
| 409 | `当前密码状态与操作不符`（已签发过，应改用 reset） |
| 503 | `账号读取失败` / `密码校验暂不可用，请稍后重试`（后者带 `Retry-After: 1`） |
| 503 | `密码保存失败` / `维护中，暂时不接受写入` |

### 5.6 `POST /api/v1/users/{id}/reset-dav-password`

轮换**已存在**的 DAV 密码，旧密码立即失效。无请求体。响应结构同 5.5。

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `用户编号无效` |
| 404 | `账号不存在或已停用` |
| 409 | `当前密码状态与操作不符`（尚未签发过，应改用 issue） |
| 503 | `账号读取失败` / `密码校验暂不可用，请稍后重试`（后者带 `Retry-After: 1`） |
| 503 | `密码保存失败` / `维护中，暂时不接受写入` |

> 5.5 与 5.6 共用同一段实现，错误集合完全相同，差别只在 `409` 的触发条件互逆。

### 5.7 `POST /api/v1/users/{id}/reset-web-password`

重置网页登录密码，**并清除该账号所有会话**。

**请求**

```json
{ "password": "" }
```

| 场景 | 行为 |
| :--- | :--- |
| `password` 为空字符串 | 服务端生成随机密码并在响应中返回 |
| `password` 非空 | 须 **12–72 字节**，**不**返回明文（操作者已知） |

**成功 200（服务端生成）**

```json
{
  "code": 0,
  "message": "ok",
  "data": { "id": 2, "sessions_cleared": true, "web_password": "..." }
}
```

**成功 200（手动指定）**

```json
{ "code": 0, "message": "ok", "data": { "id": 2, "sessions_cleared": true } }
```

> `web_password` **仅**在服务端生成时出现。前端据「响应中有无该字段」决定是否弹一次性凭据窗。

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `请求参数无效` / `用户编号无效` / `网页密码需为 12 到 72 字节` |
| 404 | `账号不存在` |
| 503 | `账号读取失败` / `密码校验暂不可用，请稍后重试`（后者带 `Retry-After: 1`） |
| 503 | `密码生成失败` / `密码保存失败` / `维护中，暂时不接受写入` |

### 5.8 `DELETE /api/v1/users/{id}/attachments`

清理**已停用**账号的附件以释放空间。

**请求**

```json
{ "confirm": "alice" }
```

`confirm` 必须**严格等于账号名**，用于防止误删。

**成功 200**

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "id": 2,
    "username": "alice",
    "released_bytes": 5242880,
    "attachments_left": 0
  }
}
```

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `请求参数无效` / `用户编号无效` / `confirm 必须是账号名本身` |
| 404 | `账号不存在` |
| 409 | `只能清理已停用账号的附件` |
| 409 | `账号仍在启用状态`（读取后被并发重新启用） |
| 503 | `账号读取失败`（查询账号信息时数据库出错） |
| 503 | `存储未就绪` / `附件清理失败，请查看服务日志` |
| 503 | `维护中，暂时不接受写入` |

> **注意是 `DELETE` 带请求体**。部分前端 fetch 封装会丢弃 DELETE 的 body，需特别处理。

### 5.9 `GET /api/v1/logs`

WebDAV 审计记录，按 `id` **倒序**。

**查询参数**

| 参数 | 类型 | 说明 |
| :--- | :--- | :--- |
| `user` | `string` | 按账号名过滤，缺省为全部 |
| `failures` | `"0" \| "1"` | `1` 表示仅 `status_code >= 400` |
| `before_id` | `number` | 游标，取上一页的 `next_before_id` |
| `limit` | `number` | 页大小，默认 **200**，上限 **1000** |

**成功 200**

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "entries": [
      {
        "request_id": "5R5YTTLWOTTHWWDESZHFOWA7PH",
        "username": "alice",
        "method": "PUT",
        "path": "/dav/alice/zotero/ABCD2345.zip",
        "file_size": 5242880,
        "status_code": 201,
        "aborted": false,
        "latency_ms": 56,
        "client_ip": "127.0.0.1",
        "created_at": "2026-11-29T08:30:09Z"
      }
    ],
    "limit": 200,
    "next_before_id": 0
  }
}
```

| 字段 | 说明 |
| :--- | :--- |
| `aborted` | `boolean \| null`。`null` 表示迁移前的旧记录，状态未知（**不要**当作 `false`） |
| `next_before_id` | 下一页游标。**为 `0` 表示已到末页**。仅在取满一整页时才非 0 |
| `file_size` | 成功 PUT 为提交字节数；成功 GET 为已写出字节数；失败通常为 0 |
| `path` | 已剥离查询串 |

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `limit 必须是正整数` / `before_id 必须是非负整数` / `failures 只能是 0 或 1` |
| 503 | `日志读取失败` |

### 5.10 `POST /api/v1/backup`

一致性热备份（`VACUUM INTO` + 可选附件拷贝）。

**请求**

```json
{ "destination": "/mnt/backup/2026-11-29", "copy_attachments": false }
```

| 字段 | 必填 | 约束 |
| :--- | :--- | :--- |
| `destination` | 是 | 绝对路径。解析符号链接后，目标仍须位于数据目录外。目标下不得已有 `database.sqlite`、`manifest.sha256.json` 或 `attachments`。 |
| `copy_attachments` | 否 | `true` 时一并拷贝附件树 |

**成功 200**

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "database_path": "/mnt/backup/2026-11-29/database.sqlite",
    "manifest_path": "/mnt/backup/2026-11-29/manifest.sha256.json",
    "attachment_bytes": 0,
    "attachment_files": 0,
    "duration_ms": 137,
    "writes_paused_ms": 118
  }
}
```

> `writes_paused_ms` 是备份期间暂停写入的时长，可用于评估对同步的影响；它必定小于等于 `duration_ms`。

`manifest_path` 指向备份完成时生成的校验清单，记录 SQLite 快照及已复制附件的相对路径、字节数和 SHA-256。仅备份数据库时，清单只包含数据库快照。

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `请求参数无效` / `destination 必须是绝对路径` |
| 400 | `destination 不能是数据目录本身` / `destination 不能位于数据目录内` |
| 409 | `目标目录已存在备份数据库` / `目标目录已存在附件树` / `目标目录已存在备份清单` |
| 409 | `已有维护窗口或备份正在进行` |
| 503 | `备份未配置` / `备份失败，请查看服务日志` |

### 5.11 `GET /api/v1/maintenance`

```json
{ "code": 0, "message": "ok", "data": { "state": "active" } }
```

`state` 取值：`"active"` | `"draining"` | `"maintenance"`（另有 `"unknown"`，正常不会出现）。

> **与 §5.12 的不对称**：该读接口在维护功能未配置（`store == nil`）时仍返回 `200 state: "active"`，而不是 `503`；同目录的 `POST /maintenance/{action}` 则返回 `503 维护模式未配置`。
>
> 前端轮询本接口做「维护中」横幅时，`active` 既表示「未进入维护」也表示「该功能未启用」，两者都无需拦截用户操作，因此无需区分。

### 5.12 `POST /api/v1/maintenance/{action}`

`action` 只能是 `enter` 或 `exit`。

| action | 行为 |
| :--- | :--- |
| `enter` | 进入维护：先 `draining`（拒绝新写、等待在途完成），再 `maintenance` |
| `exit` | 结束手动维护；已经是 `active` 时也成功。排空中或热备份持有窗口时返回 409 |

**成功 200**

```json
{ "code": 0, "message": "ok", "data": { "state": "maintenance" } }
```

**错误**

| HTTP | message |
| :-- | :--- |
| 400 | `action 只能是 enter 或 exit` |
| 409 | `已处于维护模式`（enter） / `正在排空写入或执行备份`（exit） |
| 503 | `维护模式未配置` / `进入维护模式失败，请查看服务日志` |

**维护期影响**：新发起的账号修改、凭据变更和 DAV 写入返回 `503` 并带 `Retry-After: 30`。读取和登录/登出继续服务；发起第二个备份返回 `409`，不带重试头。前端应据此显示全局横幅并禁用写按钮。

---

## 六、前端必须处理的边界情况

1. **成功恒为 `code === 0`**：整个 2xx 已归零，可直接用 `code !== 0` 判失败。需要区分 201 新建与 200 更新时读 `response.status`。
2. **`aborted` 三态**：`true` / `false` / `null`。`null` 是历史数据，渲染为「未知」而非「正常」。
3. **`next_before_id === 0` 才是末页**：不要用 `entries.length` 判断。
4. **`remaining_bytes` 已截断**：配额被下调到低于用量时返回 0，不会为负。
5. **`dav_url` 是相对路径**：必须拼 `location.origin`。
6. **一次性密码只返回一次**：`dav_password`、`web_password` 关闭弹窗后无法找回，只能重置。
7. **DELETE 带 body**：`/users/{id}/attachments` 需要 `{ "confirm": "用户名" }`。
8. **未知字段直接 400**：请求体字段名必须与文档完全一致，多传即失败。
9. **409 有两种语义**：普通冲突（如「已签发」）与业务码 `40001`（配额低于用量），后者需单独提示。
10. **`Retry-After` 是秒**：`429` 与维护期 `503` 都带，应做倒计时。

---

## 七、TypeScript 类型定义

```ts
// 通用信封
export interface Envelope<T> {
  code: number;
  message: string;
  data: T | null;
}

// 角色
export type Role = 'admin' | 'user';
export type MaintenanceState = 'active' | 'draining' | 'maintenance';

// 账号
export interface User {
  id: number;
  username: string;
  role: Role;
  quota_bytes: number;
  used_bytes: number;
  remaining_bytes: number;
  is_active: boolean;
  has_web_login: boolean;
  has_dav_password: boolean;
  sessions: number;
  created_at: string; // RFC3339 UTC
  updated_at: string;
}

// 当前用户（无 is_active / created_at / updated_at）
export interface Me {
  id: number;
  username: string;
  role: Role;
  quota_bytes: number;
  used_bytes: number;
  remaining_bytes: number;
  has_web_login: boolean;
  has_dav_password: boolean;
  sessions: number;
  dav_url: string; // 相对路径 "/dav/<name>/"
}

// 存储总览
export interface Overview {
  total_quota_bytes: number;
  used_bytes: number;
  reserved_bytes: number;
  remaining_budget_bytes: number;
  accounts: Array<{
    username: string;
    quota_bytes: number;
    used_bytes: number;
  }>;
}

// 审计日志
export interface SyncLog {
  request_id: string;
  username: string;
  method: string;
  path: string;
  file_size: number;
  status_code: number;
  aborted: boolean | null; // null = 迁移前旧记录
  latency_ms: number;
  client_ip: string;
  created_at: string;
}

export interface SyncLogPage {
  entries: SyncLog[];
  limit: number;
  next_before_id: number; // 0 = 末页
}

// 各接口的 data 形状
export interface LoginResult { user_id: number }
export interface UserList { users: User[] }
export interface CreatedUser {
  id: number; username: string; role: Role;
  quota_bytes: number; has_web_login: boolean;
}
export interface PatchedUser {
  id: number; username: string; role: Role;
  quota_bytes: number; is_active: boolean;
}
export interface DavPassword { dav_password: string; dav_url?: string }
export interface ResetWebPassword {
  id: number;
  sessions_cleared: true;
  web_password?: string; // 仅服务端生成时存在
}
export interface PurgeResult {
  id: number; username: string;
  released_bytes: number; attachments_left: 0;
}
export interface BackupResult {
  database_path: string;
  attachment_bytes: number;
  attachment_files: number;
  duration_ms: number;
  writes_paused_ms: number;
}
export interface MaintenanceStatus { state: MaintenanceState }
export interface StatusProbe { status: string }

// 业务错误码
export const CodeQuotaBelowUsage = 40001 as const;
```

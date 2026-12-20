# WS 业务消息与消息中心使用指南

> 读者：使用 NetyAdmin 基座开发通知/待办/1:1 聊天，或通过 WebSocket 向下游客户端推送标准化业务消息的后端/前端工程师。
> 适用版本：v2.3.0。
> 单一事实源：协议规则见 [WS 协议规范](../rules/ws-protocol.md) §3.1/§3.2；接口 DTO 以 [OpenAPI 契约](../../contracts/openapi/README.md) 为准；能力/端口见 [`contracts/capabilities.yaml`](../../contracts/capabilities.yaml) 与 [`internal/modules/message/module.yaml`](../../internal/modules/message/module.yaml)。

---

## 1. 分层与设计目标

消息能力分为两层，避免把实时推送当持久化队列，也避免每个业务重复定义一套 JSON：

| 层 | 负责 | 事实源 |
|----|------|--------|
| 传输/实时层 `realtime` | ticket 握手、三面（admin/client/gateway）连接、频道两级 ACL、心跳、断线重连、跨节点 Redis 广播、通用 `realtime.Publisher` | 连接状态在节点内存/Redis；不持久化业务消息 |
| 业务消息层 `BusinessMessage` | `type=message` 的下行 `payload` 统一为 `{kind,id,data,ref}`，带信封 `schema_version` | [WS 协议规范](../rules/ws-protocol.md) §3.1 |
| 持久化消息中心（`message` 模块扩展） | 通知、待办、1:1 聊天的 PostgreSQL 持久化、幂等、已读/未读、状态机、HTTP API 与 admin 消息中心 UI | PostgreSQL（WS 仅实时提示） |

核心原则：

- **DB 是先写真相源**：通知/待办/聊天先写库，提交后再尽力推送 WS；WS 是 at-most-once 提示，不承诺回放。断线/漏推由 HTTP 列表在打开面板或重连后补齐。
- **聊天发送走 HTTP**：`POST .../conversations/{id}/messages` 以 `client_msg_id` 幂等落库；WS 不承担聊天写库。
- **频道与协议唯一封装**：频道用 `channels.*`，帧类型/关闭码用 `protocol.*`，内置业务 kind/data 用 `message/api/ws`；业务代码禁止裸字符串。
- **多机无粘性**：连接可落在任意节点；`realtime.Publisher` 多机经 Redis Pub/Sub 广播（失败 fail-closed，不回退本地）；聊天 `seq` 由 PostgreSQL 事务行锁分配。
- **能力可选**：`message.notice` / `message.todo` / `message.chat` 独立按能力装配；未选能力不注册路由/端口/后台任务，admin 消息中心按 `summary.available` 隐藏对应 tab。

---

## 2. 启用与能力矩阵

配置示例（完整样例见 [`deploy/config.example.yaml`](../../deploy/config.example.yaml)）：

```yaml
deployment:
  profile: full                 # standard 含 message.notice/todo；full 额外含 message.chat + realtime + users
  topology: multi               # 单机 single；多机必须共享 Redis

users:
  enabled: true                 # C 端用户示例模块；client 聊天接口挂在 users 鉴权组 + realtime WS 面

message:
  enabled: true

realtime:
  enabled: true
  admin_origins:
    - http://localhost:5173     # 管理端浏览器 WS Origin 白名单（生产改成你的管理端源）
  # client_origins:             # C 端 H5/webview Origin 白名单（非浏览器客户端无 Origin）
  #   - https://app.example.com
```

能力与装配：

| 能力 ID | requires | 暴露端口 | 路由/子域 |
|---------|----------|----------|-----------|
| `message.notice` | `message` | `message.Notice` | admin `/admin/v1/message/center/summary`（联合）+ `/message/notices*` |
| `message.todo` | `message` | `message.Todo` | admin `/admin/v1/message/todos*` |
| `message.chat` | `message`, `users` | `message.Chat` | admin `/admin/v1/message/chat/*` + client `/client/v1/messages/chat/*` |
| `realtime.core` | `realtime` | `realtime.Hub`、`realtime.Publisher` | admin/client WS 面 + 业务消息发布 |
| `gateway.ws` | `realtime`, `gw` | `realtime.Hub`、`realtime.Publisher` | gateway WS 面 + 业务消息发布 |

- `standard` Profile = 含 `message.send/notice/todo` 与完整 admin/client HTTP 能力，但**不含 `realtime` 模块**：通知/待办落库、HTTP 读写可用，WS 推送因无 Publisher 而跳过；admin 消息中心仍可用 HTTP 打开面板。
- `full` Profile = 含 `message.notice/todo/chat` + `realtime.core` + `gateway.ws`；需同时打开 `users.enabled=true`、`message.enabled=true`、`realtime.enabled=true` 才完整工作（配置关闭模块时对应能力门禁 fail-closed）。
- 消息模块 `optional_depends_on: [realtime]`：realtime 关闭时 Publisher 为 nil，写库成功即可，推送失败不回滚业务。
- `realtime.enabled=false` 或未选 `realtime.core`/`gateway.ws` 时，不暴露 `realtime.Publisher`、不挂 WS surface。
- `message.chat` 客户端的 C 端路由挂在 `users` 的 JWT 鉴权组下：`users` 关闭时 client 聊天路由整体缺席；admin 端聊天接口仍由 admin JWT+RBAC 保护。

---

## 3. 业务消息协议与发布端口

完整字段规范/校验规则见 [WS 协议规范 §3.1–§3.2](../rules/ws-protocol.md)。核心约定：

```json
{
  "id": "01J9EVENT...",
  "type": "message",
  "channel": "admin:01J9ADMIN...",
  "ts": 1730000000000,
  "schema_version": 1,
  "seq": 42,
  "payload": {
    "kind": "message.notice.created",
    "id": "01J9NOTICE...",
    "data": { "title": "文章待审核", "summary": "请处理", "level": "warning" },
    "ref": { "type": "content.article", "id": "01J9ARTICLE..." }
  }
}
```

内置 kind（唯一常量在 `internal/modules/message/api/ws` 与 `internal/modules/realtime/api/business.go`）：

| kind | 推送频道 | `payload.id` | `data` |
|------|----------|--------------|--------|
| `message.notice.created` | 收件人个人频道：`admin:<id>` 或 `user:<id>` | 通知 ID | `title`, `summary`, `level`（`info/warning/urgent`） |
| `message.todo.created` | 负责人个人频道 | 待办 ID | `title`, `status`（`open/done/cancelled`）, `priority`（`low/normal/high`）, `due_at`, `version` |
| `message.todo.updated` | 负责人个人频道 | 待办 ID | 同上（状态/字段变化后推送） |
| `message.chat.message.created` | 会话双方的个人频道 | 聊天消息 ID | `conversation_id`, `seq`, `sender`（`{type,id}`）, `content_type`（`text`）, `body`, `client_msg_id`, `created_at`；信封 `ref={type:"message.chat.conversation", id: conversation_id}` |
| `realtime.command.invoke` | 由调用方指定合法频道 | 命令 ID（必填） | `name`, `params`, 可选 `expires_at`（即发即弃，不落库） |

下行 `message` 帧由 `realtime.Publisher.Publish(ctx, channel, msg)` 发布：

- `msg.Normalize()` 校验：`kind` 为 2–4 段小写点分（≤128）；内置 `message.*` 与 `realtime.command.invoke` 必须带 `id`；`data` 必须为 JSON object（空/null → `{}`）；`ref.type` 必填且 `ref` 仅允许 `{type,id}`；`schema_version` 缺省 1。
- `Publisher` 生成 `Envelope.id`（ULID）、分配频道 `seq`、计算帧大小 ≤ `realtime.max_frame_bytes`，并做每频道广播限速（默认 `message_rate_per_sec × 10` = 100 条/秒；其本地状态亦有界清理）。
- 错误语义：参数/帧超限等为 `realtime.ErrInvalidMessage`；发送/序号/速率/Redis 失败为 `realtime.ErrPublishFailed`；调用方**不回滚已落库业务、不重试**，只由客户端通过 HTTP 补齐。
- 下游自定义 kind 使用 `<module>.<event>` / `<module>.<entity>.<action>`；禁止占用内置 `message.*`、`realtime.*` 命名空间；示例见 [下游开发指南 §5.5](downstream-development.md#55-服务端业务消息推送realtimepublisher)。

> 说明：`realtime.command.invoke` 仅即时提示/控制（客户端只执行已注册且未过期命令，未知忽略）；关键状态修改必须走 HTTP 接口。

---

## 4. 持久化数据模型

所有表属 `message` 模块私有（号段 table_seq 180–219），无跨模块 JOIN/外键；聊天成员存在性/展示名通过组合根注入的只读目录适配 `identity.Service` / `users.Users`。

| 表 | 迁移 | 关键字段 / 约束 |
|----|------|----------------|
| `message_notices` | schema `11185` / index `12185` / seed `12685` | `id`, `recipient_type`, `recipient_id`, `title`, `summary`, `level`, `ref_type`, `ref_id`, `source_module`, `source_id`, `dedupe_key`, `read_at`, `created_by/updated_by`, `created_at/updated_at`；部分唯一索引 `(recipient_type, recipient_id, dedupe_key) WHERE dedupe_key <> ''` |
| `message_todos` | `11186` / `12186` / `12686` | `id`, `assignee_type`, `assignee_id`, `title`, `description`, `status(1 open/2 done/3 cancelled)`, `priority`, `due_at`, `ref_*`, `source_*`, `dedupe_key`, `version`, `completed_at`, `created_by/updated_by`, 时间戳；负责人+dedupe 部分唯一 |
| `message_chat_conversations` | `11187` / `12187` / `12687` | `id`, `kind(1 direct)`, `direct_key UNIQUE`, `last_seq`, `last_message_at`, `created_by_type/id`, `updated_by`, 时间戳 |
| `message_chat_members` | `11188` / `12188` / `12688` | `id` 主键, `conversation_id`, `member_type`, `member_id`, `last_read_seq`, `joined_at`, 时间戳；唯一 `(conversation_id, member_type, member_id)` |
| `message_chat_messages` | `11189` / `12189` / `12689` | `id`, `conversation_id`, `seq`, `sender_type`, `sender_id`, `client_msg_id`, `content_type(1 text)`, `body`, 时间戳；唯一 `(conversation_id, seq)`、唯一 `(conversation_id, sender_type, sender_id, client_msg_id)` |

RBAC 权限与 API 种子：`12576_rbac_message_center_seed`（12 条 admin API 对偶登记）。

### 4.1 通知（Notice）

- 每个收件人一行；`recipients` 支持 `admin` / `user` 字符串类型，`admin` 端预建接口只返回/操作当前登录管理员的通知。
- `dedupe_key` **必填**（≤256）且在同收件人维度唯一；重复调用返回既有 ID，不重复落库、不重复推送。多收件人请求在写入前完成全部参数校验，避免部分收件人落库。
- 字段限制：`title` 1–200 字；`summary` ≤500 字；`level` 默认 `info`；`ref_type/ref_id` 可空且必须成对规范；`source_module/source_id` 可选 ≤128。
- 读状态：`read_at IS NULL` 即未读；`POST /read-all` 批量已读；单条已读幂等；仅收件人本人可读（他人 ID 视为 404）。
- 写入成功且 `realtime` 可用时推送 `message.notice.created` 到 `admin:<id>` 或 `user:<id>`。

### 4.2 待办（Todo）

- 字段限制：`title` 1–200、`description` ≤2000、`priority` 默认 `normal`、`due_at` 可选 RFC3339、`dedupe_key` 必填 ≤256。
- 状态机：`open`（创建默认）→ `done`（完成）或 `cancelled`（取消）；终态不可再迁移（`done` 再 complete 幂等成功，`done` 再 cancel 返回状态冲突，其他非法迁移返回 409）。
- 更新使用 `version` CAS（`UpdateStatus WHERE id AND version AND status`），冲突时服务内重读重试收敛。
- admin HTTP 只允许当前管理员操作**自己的**待办：非负责人完成/取消返回 404（不暴露他人待办是否存在）。
- 创建成功推送 `message.todo.created`；状态迁移成功推送 `message.todo.updated` 到负责人个人频道（`admin:<id>` 或 `user:<id>`）。

### 4.3 1:1 聊天（Chat）

- 仅支持直接会话：允许 `admin ↔ admin`、`admin ↔ user`；禁止 `user ↔ user` 与自聊；会话双方主体必须存在（目录校验失败映射 404 或 503）。
- `EnsureDirect` 以规范化 `direct_key`（两端按固定顺序拼接）唯一：重复创建返回同一 `conversation_id`；成员关系幂等写入。
- 发送消息：
  - `client_msg_id` 必填（`^[A-Za-z0-9._:-]{1,128}$`），在同一 `(conversation_id, sender_type, sender_id)` 内唯一；重复请求返回原消息且不重复推送 WS。
  - 发送事务内 `SELECT ... FOR UPDATE` 锁定会话行，校验发送者为会话成员，原子递增 `last_seq` 作为 `seq`（同会话唯一）；并发发送不会产生重复序号。
  - `body` 必填且非空白（≤4000 字）；`content_type` 首版仅 `text`（缺省 `text`）。
  - 落库成功后才推送 `message.chat.message.created` 给会话所有成员的个人频道；失败不推送，HTTP 重试以 `client_msg_id` 去重。
- 读取：
  - `ListMessages` 仅成员可读（非成员 404）；游标分页 `before_seq/page_size`（`before_seq` 缺省/0=最新页，传入上一页响应的 `next_before_seq` 取更早消息；`page_size` 默认 20、最大 100），每页按 `seq` 升序返回，响应 `{messages, has_more, next_before_seq}`。
  - `MarkRead(last_read_seq)` 单调推进 `last_read_seq = GREATEST(last_read_seq, LEAST(seq, conversation.last_seq))`，不能倒退/越界；未读数只统计 `seq > last_read_seq` 且发送者不是自己的消息。
  - 会话列表返回对端资料（`admin` 从 identity、`user` 从 users 只读目录补全）、最后一条消息与未读数；总未读 = 所有会话未读数之和。

---

## 5. HTTP API

### 5.1 Admin 面（JWT + RBAC；权限码见下）

| 方法 | 路径 | 权限码 | 说明 |
|------|------|--------|------|
| GET | `/admin/v1/message/center/summary` | `admin.message.center.summary` | `{notice_unread, todo_open, chat_unread, total, available:{notice,todo,chat}}`；`available` 由能力开关决定 |
| GET | `/admin/v1/message/notices?page=&page_size=` | `admin.message.notice.list` | 当前管理员通知列表（分页信封） |
| POST | `/admin/v1/message/notices/{id}/read` | `admin.message.notice.read` | 单条已读（幂等；他收件人 404） |
| POST | `/admin/v1/message/notices/read-all` | `admin.message.notice.read` | 当前管理员全部已读，返回更新条数 |
| GET | `/admin/v1/message/todos?status=open&page=&page_size=` | `admin.message.todo.list` | 当前管理员待办（默认 `open`；`status=all/done/cancelled` 可查） |
| POST | `/admin/v1/message/todos/{id}/complete` | `admin.message.todo.write` | 完成自己的待办（非本人 404） |
| POST | `/admin/v1/message/todos/{id}/cancel` | `admin.message.todo.write` | 取消自己的待办（非本人 404） |
| GET | `/admin/v1/message/chat/conversations?page=&page_size=` | `admin.message.chat.list` | 当前管理员的会话列表（对端/最后消息/未读） |
| POST | `/admin/v1/message/chat/conversations` | `admin.message.chat.write` | 确保直接会话：`{peer_type:"admin"\|"user", peer_id}` → `{conversation_id}` |
| GET | `/admin/v1/message/chat/conversations/{id}/messages?before_seq=&page_size=` | `admin.message.chat.list` | 会话消息（游标分页 `{messages,has_more,next_before_seq}`；成员校验；每页按 seq 升序） |
| POST | `/admin/v1/message/chat/conversations/{id}/messages` | `admin.message.chat.write` | 发送消息：`{client_msg_id, content_type?, body}`，幂等 |
| POST | `/admin/v1/message/chat/conversations/{id}/read` | `admin.message.chat.write` | 推进已读游标：`{last_read_seq}` |

> 权限码共 7 个：`admin.message.center.summary`、`admin.message.notice.list/read`、`admin.message.todo.list/write`、`admin.message.chat.list/write`。能力关闭时对应路由不注册（404），权限种子仍可保留；将权限授予角色由 RBAC 管理页完成（super-admin 通配默认具备）。

### 5.2 Client 面（User JWT；`users.enabled=true` 且 `message.chat` 选中）

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/client/v1/messages/chat/conversations?page=&page_size=` | 当前用户会话列表 |
| GET | `/client/v1/messages/chat/conversations/{id}/messages?before_seq=&page_size=` | 消息列表（成员校验；游标分页 `{messages,has_more,next_before_seq}`；每页 seq 升序） |
| POST | `/client/v1/messages/chat/conversations/{id}/messages` | 发送 `{client_msg_id, content_type?, body}`（`client_msg_id` 幂等） |
| POST | `/client/v1/messages/chat/conversations/{id}/read` | 推进 `{last_read_seq}` |

C 端不提供创建会话的 `ensure` 端点：用户只能查看/发送自己已是成员的会话；由管理员在 admin 面发起会话写入成员后，C 端会话列表可见。C 端通知/待办的预建 HTTP 面未提供（平台 Port 可面向 `user` 推送，UI 由下游按需接入）。

---

## 6. Admin 消息中心 UI

实现文件：[`admin/src/layouts/components/Header/components/Message.vue`](../../admin/src/layouts/components/Header/components/Message.vue)、`MessageChat.vue`、`MessageNewChat.vue`；状态在 [`admin/src/stores/modules/messageCenter.ts`](../../admin/src/stores/modules/messageCenter.ts)。

- **顶栏铃铛**：`aria-label="消息中心"`；badge 显示 `summary.total`（通知未读 + 未完成待办 + 未读聊天，超过 99 显示 99+），为 0 隐藏。
- **三个 tab 按能力显示**：`summary.available.todo/notice/chat` 为 false 的 tab 不渲染；若当前 tab 不可用自动切到第一个可用 tab。尚无可用 tab 时仅展示空面板。
- **独立状态与重试**：汇总/每个 tab 均有加载中、空态、失败重试（按钮重新拉取）；列表有“加载更多”（达到 total 隐藏）；聊天气泡面板支持“加载更早消息”。
- **通知**：
  - 点击未读通知先调用已读接口；成功后执行白名单跳转（接口失败由 HTTP 拦截器提示，不继续跳转）：
    - `ref.type=content.article` → `/content/articles?article_id=<ref.id>`，文章页自动打开编辑抽屉；
    - `ref.type=message.chat.conversation` → 打开聊天弹窗并加载会话；
    - 其他/空 `ref.type` 仅标记已读，不执行任意 URL 跳转。
  - “全部已读”调用批量接口并刷新汇总。
- **待办**：展示标题/描述/优先级/截止时间；点击条目按 `ref` 跳转（同白名单）；“完成/取消”操作有全局 `todoBusy` 防重复提交，取消前弹出确认框；完成后从当前 open 列表移除并刷新汇总。
- **聊天**：
  - 会话条目展示对端名称/类型标签、最后消息摘要、时间、未读数；点击打开 `MessageChat` 弹窗，加载最新一页消息并推进已读（仅当会话有未读时）。
  - 发送消息有 `sending` 防重复；**重试复用 pending `client_msg_id`**（同一会话+同一正文+上次未成功）；发送成功清空输入框并重载当前会话/会话列表/汇总。
  - 关闭聊天弹窗会清空活动会话与 pending 发送状态，避免后台收到新消息时自动标记已读（修复前缺陷）。
  - “发起会话”`MessageNewChat`：选择对象类型（管理员/用户）并加载启用列表，调用 ensure 接口创建/定位直接会话并打开聊天窗。
- **WS 生命周期**：
  - 复用 `getWsClient()` 单例（ticket 握手 → hello → 订阅 `admin:<adminID>`）；只在组件挂载/登录态恢复时启动、退出/卸载关闭；连接失败由客户端退避重连。
  - 监听 `status=connected` 后执行 `refreshAfterReconnect()`：重拉 summary、三个 tab 列表与当前会话消息/已读，补齐断线期间数据。
  - `online` 事件/页面可见时调用 `ws.wake()` 唤醒退避重连；终态关闭码（1008/4006/4007）不重连（详见客户端接入指南 §4.5）。
  - 收到 `type=message` 业务帧：以 `frame.id` 去重（集合有界 1000），按 `payload.kind` 前缀刷新对应 tab/汇总；未知 kind/字段忽略。
- 权限：页面由 admin 路由与权限码保护；消息中心按钮位于 Header，需已登录且具备相应权限才能访问接口。

---

## 7. 多机、可靠性与扩展

| 主题 | 行为 |
|------|------|
| 事实源 | PostgreSQL 为唯一真相源；WS 推送 best-effort，at-most-once；不提供持久化消息回放窗口 |
| 断线补偿 | 客户端重连后调用 `/message/center/summary` + 各列表 HTTP 接口重新同步；聊天会话打开时重拉最新页并推进已读 |
| 多机广播 | `realtime.Publisher` 在 `topology=multi` 下通过 Redis Pub/Sub 发布 `na:{env}:realtime:ch:{channel}`；Redis 不可用/发布失败 fail-closed（不回退本地、不假装成功），返回 `ErrPublishFailed`；single 拓扑走本地 surface |
| 序号 | Publisher 分配频道 `seq`：有协调面走 `coordination.IncrSequence(na:{env}:realtime:seq:{channel}, TTL=10m)`，single 无协调面用有界进程内计数（空闲回收） |
| 聊天并发 | 会话行锁 + `last_seq` 自增；唯一 `(conversation_id, seq)` 兜底；客户端按 `conversation_id + seq` 排序、按消息 ID / `client_msg_id` 去重 |
| 幂等 | 通知/待办 `dedupe_key` 唯一；聊天 `client_msg_id` 唯一；已读游标 `GREATEST/LEAST` 单调；待办版本 CAS 重试 |
| 越权隔离 | 通知/待办查询按当前管理员/负责人过滤；聊天成员校验在所有列表/发送/已读路径执行；跨管理员待办操作返回 404；client 只能访问自己参与的会话 |
| 能力关闭 | 未选能力不注册对应路由、不暴露端口、不订阅/发布；admin UI 按 summary.available 隐藏 tab；realtime 关闭时 message 仍可独立落库与 HTTP 读写 |
| 观测 | `realtime.Publisher` 失败/限流/序号不可用记 `na_realtime_dropped_total{surface="publisher",reason}`；推送失败结构化日志含 `kind/channel/event_id`（不记录正文）；普通消息走既有 HTTP 访问日志/审计规范 |
| 扩展点 | 下游业务模块通过 `message.Notice/Todo/Chat` 端口创建数据，或通过 `realtime.Publisher` 推送自定义 kind；禁止直接写 Redis、调用本地 Hub、手拼频道或直写 `message_*` 表 |

```go
// 下游发通知（dedupe_key 必填；realtime 可选）
notice, err := module.ResolveAs[messageapi.Notice](registry.Services, "message.Notice")
_, err = notice.Create(ctx, messageapi.NoticeInput{
    Title: "订单待处理", Summary: "订单 o-1 已支付", Level: "warning",
    Ref: &messageapi.Ref{Type: "order.detail", ID: "o-1"},
    Recipients: []messageapi.Recipient{{Type: "admin", ID: adminID}},
    SourceModule: "order", SourceID: "o-1", DedupeKey: "order.paid:o-1", CreatedBy: "order",
})
```

更多 Go 调用示例见 [下游开发指南 §5.5](downstream-development.md#55-服务端业务消息推送realtimepublisher)；客户端帧/重连示例见 [客户端接入指南 §4](client-integration.md#4-client-面websocket-接入)。

---

## 8. 排错速查

| 现象 | 排查 |
|------|------|
| 消息中心接口 404 / 无铃铛数据 | 检查 `message.enabled`、能力选择（`standard` 仅 notice/todo；chat 需 `full` 或显式能力+`users` 模块）、`12576` 迁移是否执行 |
| 接口 403 | 当前管理员角色未被授予对应 7 个权限码之一（super-admin 通配默认通过） |
| C 端聊天接口 404 | `users.enabled=false`、未选 `message.chat` 能力或 `deployment.profile/modules` 未含用户模块 |
| 通知点击不跳转 | `ref.type` 不是白名单（`content.article` / `message.chat.conversation`）或缺少 `ref.id` |
| WS 收不到实时更新 | 检查 `realtime.enabled=true`、选了 `realtime.core`、浏览器 Origin 命中 `realtime.admin_origins`、账号下 WS 连接是否被关闭（4006=发协议外帧；4001=ticket 过期需重签）；不连 WS 时仍可用 HTTP 刷新 |
| 聊天消息重复/丢失 | 发送必须用唯一 `client_msg_id` 并在重试复用；WS 漏推后重新调用消息列表覆盖/去重；服务端按成员与分页补齐 |
| 多机推送失败日志 `publisher broadcast failed` | 检查多机共享 Redis 与 `namespaceRoot` 前缀一致；multi 模式发布失败按设计 fail-closed，不本地兜底 |
| 通知/待办未出现 WS 推送 | `standard` Profile 不含 realtime，属预期（仅落库+HTTP）；启用 `realtime`/`realtime.core` 并注入 Publisher 后才有实时推送 |

---

适用版本 v2.3.0

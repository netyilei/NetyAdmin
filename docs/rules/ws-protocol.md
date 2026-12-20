# WebSocket 协议与命名规范（V2）

> 版本：v1.2 · 2026-12-20
> 适用范围：gateway / admin / client 三端 WS
> 单一事实源：`modules/realtime/api/protocol/`（消息类型、关闭码、信封）、`modules/realtime/api/`（通用业务消息/Publisher 契约与 realtime 命令 kind）、`modules/message/api/ws/`（消息中心内置 kind/data）与 `modules/realtime/api/channels/`（频道命名与 ACL）

---

## 1. 入口与握手

| Surface | Ticket 端点 | 连接端点 | 鉴权 |
|---------|------------|---------|------|
| gateway | `POST /gateway/v1/ws/tickets`（AppKey + HMAC） | `GET /gateway/v1/ws?ticket=…` | App 签名 |
| admin | `POST /admin/v1/ws/tickets`（Admin JWT） | `GET /admin/v1/ws?ticket=…` | Admin JWT + RBAC |
| client | `POST /client/v1/ws/tickets`（User JWT） | `GET /client/v1/ws?ticket=…` | User JWT |

规则：

- **禁止把 JWT/AppSecret 放在 URL**；URL 只允许一次性 ticket。
- ticket：单次使用、60s 过期、绑定 `surface + 身份 + 允许频道集合`，Redis 存储；**没有 Redis 时不创建 ticket 面，WS 面 fail-closed（single 拓扑要启用 WS 也需 Redis）**。
- ticket 过期细分：Redis 键保留期 = 2×逻辑 TTL（过期桶）；握手被拒的票在桶内按 payload 过期时间返回 `18502`，超桶/已用/未发/跨面统一 `18501`（存储层不可辨）。
- 握手必须校验 `Origin`（浏览器）与 `X-Forwarded-Proto`（代理场景）；不通过返回 403。
- 浏览器 Origin 白名单按面配置：admin=`realtime.admin_origins`、client=`realtime.client_origins`（H5/webview 等 C 端浏览器形态）；空=拒所有带 Origin 请求，非浏览器客户端（App/SDK，无 Origin）不受影响。gateway 面不设 Origin 白名单——AppSecret 不进浏览器，第三方 WS 只能由服务端签名接入。
- `Upgrade` 路径必须绕过 `http.TimeoutHandler`（V1 只豁免 SSE，V2 为 Upgrade 增加豁免）。
- 握手成功后返回 `hello` 帧（含 `protocol_version`、`conn_id`、`heartbeat_interval`）。

---

## 2. 频道命名与 ACL

| 频道格式 | 归属 | ACL |
|---------|------|-----|
| `user:<userID>` | C 端用户私有 | 仅本人 |
| `admin:<adminID>` | 管理员私有 | 仅本人 |
| `app:<AppKey>:<channel>` | 外部 App | Scope：`ws.channel.<pattern>` |
| `topic:<name>` | 受控业务主题 | 仅 admin 且需权限码 `ws:channel:<name>`；client/gateway 拒绝 |

规则：

- 频道名由 `channels.User(id)`、`channels.Admin(id)`、`channels.App(appID, name)`、`channels.Topic(name)` 生成；**禁止字符串拼接**。
- 频道名不含 PII（禁止手机号/邮箱/姓名）；只用不可变 ID。
- 频道长度 ≤ 128；`<name>` 只允许小写字母、数字、`-`、`_`、`.`。
- 订阅与消息两级 ACL：`subscribe` 时校验一次，每条消息发送前再校验（防止权限变更后仍可发）。
- `ChannelAuthorizer` 由各 surface 提供（实现见 `cmd/netyadmin/access.go`）：
  - gateway：仅 `app:<本AppKey>:<name>`，name 匹配 App scope `ws.channel.<pattern>`（`path.Match` glob）；其他频道一律拒绝；
  - admin：`admin:<id>` 仅本人；`topic:<name>` 需权限码 `ws:channel:<name>`；`user:`/`app:` 拒绝；
  - client：仅 `user:<self>` 私有频道；`topic:`/`admin:`/`app:` 拒绝（公开频道白名单当前无消费者，未开放）。

---

## 3. 消息信封

```json
{
  "id": "01J9Z4A1B2C3D4E5",
  "type": "message",
  "channel": "user:01J9Z3K4Y7Q2M8N1",
  "payload": {},
  "ts": 1730000000000,
  "request_id": "…",
  "trace_id": "…",
  "schema_version": 1,
  "seq": 42
}
```

| 字段 | 必填 | 说明 |
|------|------|------|
| `id` | 是 | ULID；消息唯一 ID，用于幂等/去重 |
| `type` | 是 | 消息类型常量（见 §4） |
| `channel` | 视类型 | 订阅/消息类必填 |
| `payload` | 否 | 业务负载；JSON；≤ 64KB |
| `ts` | 是 | 服务端毫秒时间戳 |
| `request_id` | 否 | 关联 HTTP 请求 |
| `trace_id` | 否 | 链路追踪 |
| `schema_version` | 是 | 负载 schema 版本；只加字段 |
| `seq` | 否 | 频道内序号，用于排序/断线续传 |

约束：

- 单帧 ≤ 64KB；超限返回 `4004 payload_too_large` 并保持连接（或按策略关闭）。
- 禁止在 payload 中放密钥、完整 PII；遵循模块数据分级。
- 未知字段必须忽略（向前兼容）。

### 3.1 业务消息格式（BusinessMessage）

所有服务端下行业务消息 `type=message` 的 `payload` 统一为：

```json
{
  "kind": "message.notice.created",
  "id": "01J...",
  "data": {},
  "ref": { "type": "content.article", "id": "01J..." }
}
```

| 字段 | 必填 | 说明 |
|------|------|------|
| `kind` | 是 | 小写点分事件名，2–4 段：`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*){1,3}$`，≤128；内置 `message.*` / `realtime.*` 保留 |
| `id` | 内置必填 | 业务资源 ID（通知/待办/聊天消息/命令 ID）；自定义 kind 可空；信封 `id` 始终是事件唯一 ID |
| `data` | 是 | 业务对象（JSON object）；无字段时 `{}` |
| `ref` | 否 | 内部跳转/关联目标 `{type,id}`；禁止任意 URL/HTML；客户端用白名单映射路由 |

- 信封 `schema_version` 即业务 payload schema 版本（默认 1）；只加字段，破坏式变更升版本或新增 kind。
- WS 业务字段统一 `snake_case`；客户端必须忽略未知 kind、未知字段、未知类型，不报错不断连。
- 业务消息不放密钥、完整 PII、预签名 URL；附件只放业务/存储引用 ID。

内置 kind：

| kind | 语义 | `data` |
|------|------|--------|
| `message.notice.created` | 通知创建/推送 | `title`, `summary`, `level`（`info|warning|urgent`）；`ref` 可指向业务页 |
| `message.todo.created` / `message.todo.updated` | 待办创建/状态或字段变化 | `title`, `status`（`open|done|cancelled`）, `priority`（`low|normal|high`）, `due_at`（RFC3339/null）, `version` |
| `message.chat.message.created` | 1:1 聊天新消息 | `conversation_id`, `seq`（DB 会话内持久序号，与信封频道 `seq` 不同）, `sender`（`{type:"admin|user", id}`）, `content_type`（首版 `text`）, `body`, `client_msg_id`, `created_at`；信封 `ref={type:"message.chat.conversation", id: conversation_id}` |
| `realtime.command.invoke` | 服务端→客户端即时指令 | `name`, `params`, 可选 `expires_at` |

- 内置 kind 与 `data` 结构唯一 owner：消息中心四类在 `modules/message/api/ws/`；命令 kind 在 `modules/realtime/api/business.go`；业务代码只引用 owner 常量/结构体，禁止手写或复制第二份 kind 字符串。
- 下行推送是 at-most-once 实时提示；通知/待办/聊天以 DB 为准，断线/漏推通过 HTTP 列表与游标补齐；本版本**不提供 WS 持久化回放窗口**。
- 聊天发送可靠写入走 HTTP（`client_msg_id` 幂等，会话内 `seq` 由事务行锁分配）；WS 不承担聊天落库。
- `realtime.command.invoke` 即发即弃，客户端只执行已注册且未过期的命令，未知忽略；关键状态修改走 HTTP。
- 下游自定义 kind 必须以 `<module>.<event>` 或 `<module>.<entity>.<action>` 命名，并用信封 `schema_version` 管理 payload 演进；`message.*` 与 `realtime.*` 命名空间保留给基座内置 kind，下游不得占用。

### 3.2 服务端推送端口

`realtime.Publisher`（`modules/realtime/api/business.go`；注册名 `realtime.Publisher`，方法 `Publish(ctx, channel, msg) (eventID string, err error)`）是业务模块服务端推送的唯一合规入口：

- 目标频道必须由 `realtime/api/channels` 构造并通过格式校验；禁止手拼频道、直接写 Redis 或调用本地 `Hub.PublishChannel` 绕过跨节点广播。
- 校验：`Message.Normalize()` 校验 `kind` 正则（2–4 段、≤128）、内置 `message.*`/`realtime.command.invoke` 必带 `id`、`ref.type` 必填（若有 ref）、`data` 为合法 JSON object（空/null 归一为 `{}`）；编码后帧大小 ≤ `realtime.max_frame_bytes`；违规返回 `realtime.ErrInvalidMessage`。
- 投递：每次发布生成信封 ULID `id`，按频道分配 `seq`（有协调面走 `coordination.IncrSequence(na:{env}:realtime:seq:{channel}, TTL 10m)`；single 无协调面用有界进程内计数并空闲回收）；每频道广播限速默认 `message_rate_per_sec × 10`（默认配置 100 条/秒），超限丢弃并计数。
- 拓扑：single 经本地已注册 surface 的 `DeliverLocal` 投递，保留逐订阅者二级 ACL 与指标；multi 经 Redis Pub/Sub 广播（`broadcastPrefix(root)+channel`）。**multi 下 Redis 发布失败 fail-closed：返回 `realtime.ErrPublishFailed`，禁止本地回退**（`state-policies` `multi.local_fallbacks=forbidden`）。
- 失败计数/日志：发布失败、限流、序号不可用、广播失败记 `na_realtime_dropped_total{surface="publisher",reason}`（reason 如 `broadcast_rate`/`seq_unavailable`/`broadcast_failed`），日志含 `channel/kind/event_id`，禁止记录完整 payload。
- 调用语义：push 是 best-effort——业务数据先落库/提交，再推送；推送失败不返回业务写失败、不回滚、不重试，客户端重连或打开面板时用 HTTP 补齐。`standard` Profile 不含 `realtime` 模块时 Publisher 缺席（消息中心仅落库+HTTP）。

---

## 4. 消息类型

### 4.1 客户端 → 服务端

| 类型 | 说明 | 关键字段 |
|------|------|---------|
| `subscribe` | 订阅频道 | `channel`, `since_seq?` |
| `unsubscribe` | 取消订阅 | `channel` |
| `message` | 上行业务消息 | `channel`, `payload` |
| `ping` | 心跳 | `ts` |
| `ack` | 确认收到（可选） | `id` |
| `resume` | 断线续传（可选） | `channel`, `last_seq` |

### 4.2 服务端 → 客户端

| 类型 | 说明 | 关键字段 |
|------|------|---------|
| `hello` | 握手成功 | `conn_id`, `protocol_version`, `heartbeat_interval` |
| `subscribed` | 订阅成功 | `channel`, `seq` |
| `unsubscribed` | 取消成功 | `channel` |
| `message` | 下行消息 | `id`, `channel`, `payload`, `seq` |
| `pong` | 心跳响应 | `ts` |
| `ack` | 上行确认（可选） | `id` |
| `error` | 错误帧 | `code`, `message_key`, `channel?` |
| `close` | 服务端关闭通知 | `close_code`, `reason` |

规则：

- 类型常量定义在 `modules/realtime/api/protocol/types.go`；禁止手写字符串。
- 新增类型必须向后兼容：旧客户端忽略未知类型。
- `error` 帧的 `code` 使用 `22xxx`（admin）/`32xxx`（client）/`18xxx`（gateway）WS 状态码，不与 HTTP 状态码混用。

---

## 5. 关闭码（Close Code）

| 码 | 含义 | 触发 |
|----|------|------|
| `1000` | Normal Closure | 客户端主动正常关闭 |
| `1001` | Going Away | 服务端优雅关闭/滚动升级 |
| `1008` | Policy Violation | 鉴权失败/频道越权 |
| `1013` | Try Again Later | 过载/背压/限流 |
| `4001` | Auth Expired | ticket/JWT 过期（应用码） |
| `4002` | Channel Denied | 频道 ACL 拒绝 |
| `4003` | Rate Limited | 消息速率超限 |
| `4004` | Payload Too Large | 单帧超限 |
| `4005` | Duplicate Connection | 同身份连接数超限 |
| `4006` | Protocol Violation | 非法帧/未知类型/格式错误 |
| `4007` | Session Revoked | 令牌吊销/账号禁用 |
| `4008` | Server Error | 服务端内部错误 |

规则：

- 应用码 `4000-4999` 由本规范独占；下游不得占用；需要扩展时用 `5000-5999` 并向基座登记。
- 关闭前服务端应发送 `close` 帧（含 `close_code`/`reason`），再发 WebSocket Close 帧。
- 关闭码常量定义在 `modules/realtime/api/protocol/close.go`。

---

## 6. 连接与消息限制

| 项 | 默认 | 可配置 | 说明 |
|----|------|--------|------|
| 单连接频道数 | 100 | 是 | 超限 `error` + 拒绝订阅 |
| 单用户连接数 | 5 | 是 | 超限关闭最旧连接（`4005`）；按 `principal.Type` 分型计数 |
| 单 App 连接数 | 10,000 | 是 | 超限关闭最旧同型连接（`1013`）；app principal 独立桶 |
| 节点全局连接总数 | 100000（`realtime.max_conns_total`；0=显式不限） | 拒绝新连接（资源上限红线） |
| 单帧大小 | 64KB | 是 | 超限 `4004` |
| 消息速率（每连接） | 10/s | 是 | 超限 `4003` |
| 消息速率（每 App） | 1000/s | 是 | gateway app principal 应用维度滑窗（`gateway_app` 策略，与 HTTP 面同名）；超限 `4003` |
| 广播速率（每频道） | 100/s（`message_rate_per_sec × 10`） | 是 | 超限丢弃并计数（`broadcast_rate`）；单节点有界窗口 |
| 发送队列 | 64 | 是 | 满则慢消费者断开（`1013`） |
| 心跳间隔 | 30s | 是 | `ping`/`pong` |
| 空闲超时 | 90s | 是 | 无 pong 关闭（`1001`） |

规则：

- 所有限制必须通过配置，不允许硬编码；默认值写在 `kernel/config.Realtime`（唯一源——realtime 模块不声明私有配置结构，运行面注入消费；`config.validate` 对 9 个数值项启动期 >0 fail-fast，显式非正值=拒启）。
- 慢消费者策略：队列满 → 记录指标 → 发 `1013` 关闭；禁止无限缓冲。
- 计数分层：连接数/连接级速率窗口=单节点内存（§9 连接归属节点）；频道 `seq` 与 App 维度限流有协调面时走 Redis（`coordination.IncrSequence` / `AllowByPolicy("gateway_app")`）；single 无 Redis（coord=nil）时频道 `seq` 用进程内计数，App 维度限流直通（无跨节点保证，仅单机语义）；multi 协调面失败按 fail-closed。

---

## 7. 心跳、重连与续传

- 服务端每 30s 发 `ping`；客户端回 `pong`；90s 无响应关闭。
- 客户端重连使用指数退避（1s→2s→4s…上限 30s，带 jitter），每次重连重新签 ticket。
- 终态关闭码 `1008`（策略违规）/`4006`（协议违规）/`4007`（令牌吊销/账号禁用）**停止自动重连**（修正后或重新登录再建立新连接）；`4001` 过期需重新签 ticket 后重连。参考实现 `admin/src/core/ws/client.ts` 在网络恢复/页面可见时通过 `wake()` 唤醒退避重连，不改变上述终态判定。
- 重连成功后客户端必须重拉业务快照（HTTP 列表/summary）；WS 不保证补偿。
- 续传（可选协议扩展，**本版本不提供消息窗口**）：
  - 客户端 `resume` 携带 `channel + last_seq` 时返回 `error` 帧（`resume_unavailable`）——
    客户端重新订阅，需要补齐的历史走 HTTP 拉取；
  - 保留再投（重放）能力，是后续可选的窗口实现；启用时的语义：服务端按频道保留
    最近窗口内消息，超窗/未启用统一按上述错误帧处理。
- 续传不是默认承诺；需要强一致的业务应走 HTTP 拉取。

---

## 8. 投递、顺序与幂等

| 维度 | 约定 |
|------|------|
| 投递语义 | 默认 at-most-once；需要确认时客户端发 `ack`（可选）；通知/待办/聊天以 DB 为事实源，WS 仅实时提示 |
| 顺序 | 单频道 FIFO（信封 `seq` 递增）；不承诺跨频道/全局顺序；聊天消息 `seq` 是会话内 DB 序号（与信封 `seq` 独立） |
| 去重 | 消费方按信封 `id` 幂等；服务端重发保留同一 `id`；聊天客户端按消息 `id`/`client_msg_id` 去重，通知/待办 `dedupe_key` 幂等落库 |
| 重放 | 本版本不提供持久化 WS 回放；`resume` 返回不可用，强一致业务走 HTTP（聊天按 `before_seq/page_size` 游标翻页） |
| 背压 | 有界队列 + 慢消费者断开；禁止阻塞 Hub |

---

## 9. 多节点

- 每个 edge 节点运行本地 Hub；连接归属节点。
- 频道广播：发布到 Redis Pub/Sub `na:{env}:realtime:ch:{channel}`；节点只订阅本地有订阅者的频道。
- 服务端业务消息发布：`realtime.Publisher` 在 multi 下直接 PUBLISH 到广播频道并由各节点 surface 回环投递（统一路径防双投）；发布失败 fail-closed，不做本地回退；single 走本地 surface。
- 定向消息：连接注册表记录 `node_id`；发到节点专属频道或广播后按 `conn_id` 过滤。
- 不需要粘性会话；LB 使用 least-connections 即可。
- 在线状态：`na:{env}:realtime:presence:{surface}:{id}` + 心跳 TTL。
- 节点下线：连接自然断开；客户端重连到其他节点；在线状态 TTL 过期；业务数据经 HTTP 补齐。

---

## 10. 安全

- ticket 单次、短 TTL、绑定身份与频道集合；禁止复用。
- 订阅/消息两级 ACL；权限变更通过事件使本地 ACL 缓存失效。
- 握手校验 Origin；生产限制允许的来源。
- 输入校验：帧结构、类型白名单、payload 大小、频道格式。
- 禁止在频道名/payload 中放密钥；PII 按模块数据分级脱敏。
- 连接级审计：surface/identity/channel/close_code/peer IP；异常关闭计入安全记录。

---

## 11. 观测

| 指标 | 说明 |
|------|------|
| `na_realtime_connections{surface,node_id}` | 当前连接数 |
| `na_realtime_messages_total{surface,direction,type,node_id}` | 消息量（in=上行/out=下行） |
| `na_realtime_dropped_total{surface,reason,node_id}` | 丢弃/慢消费者（`slow_consumer`/`send_blocked`/`broadcast_rate`/`broadcast_failed`/`seq_unavailable`；Publisher 的 `surface="publisher"`） |
| `na_realtime_close_total{surface,code,node_id}` | 关闭原因分布 |
| `na_realtime_subscribe_denied_total{surface,node_id}` | ACL 拒绝 |
| `na_realtime_ticket_issued_total{surface,node_id}` | ticket 签发 |

- 所有指标由 `kernel/observability` 统一注入 `node_id` ConstLabel（多机按节点区分；实际标签名见 `/metrics`）。
- 日志：`conn_id/surface/principal/channel/close_code`；Publisher 失败日志含 `channel/kind/event_id`；禁止记录完整 payload。
- 追踪：握手与消息处理带 `trace_id`；跨节点广播保留 trace。

---

## 12. 治理与 CI

- 协议常量唯一来源：`modules/realtime/api/protocol/`；业务代码禁止手写类型/关闭码。
- 频道唯一来源：`modules/realtime/api/channels/`；禁止字符串拼接。
- 业务消息 kind 唯一来源：内置消息中心 `modules/message/api/ws/`，命令 `modules/realtime/api/business.go`；禁止业务模块复制 kind 字符串。
- `realtime.Publisher` 端口对偶：`contracts/capabilities.yaml` 的 `realtime.core`/`gateway.ws` 均声明 `[realtime.Hub, realtime.Publisher]`；`modules/realtime/module.yaml` 声明 `Publish` 方法并在 `Init` Expose（能力关闭/配置关闭时不暴露）。
- 协议版本：`hello.protocol_version`；破坏式变更升版本并保留旧版本一个窗口。
- 契约测试：握手/订阅 ACL/背压/重连/续传/多节点广播/关闭排空；消息中心内置 kind 形状测试（`message/api/ws/ws_test.go`）与 Publisher 校验/单机/多机/失败不回退测试（`realtime/publisher_test.go`）。
- CI 扫描：`"user:" +`、`"topic:" +`、裸 `4001` 等模式 → 失败；`check-rbac-perms` 校验消息中心权限码与路由三元组对偶。
- 文档：协议变更必须更新本文件、消息中心指南（`docs/guide/ws-message-center.md`）与事件/状态码登记。

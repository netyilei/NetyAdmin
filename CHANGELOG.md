# 更新日志

本文件记录 NetyAdmin 基座的对外能力变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本遵循[语义化版本](https://semver.org/lang/zh-CN/)。

## [2.3.0] - 2026-12-20

### Added

- **内容/文章模块 `content`**：无限层级分类（单分类 + 未分类；事务内 PG advisory lock 防环 + 乐观锁 + 删除保护）、文章生命周期（草稿 / 已发布 / 已隐藏 / 未来发布时间自动定时 / 回收站软删 / 恢复 / 彻底删除）、置顶、标题颜色（默认 `#303133`）、封面图、发布人快照；后台列表默认文章时间倒序。
- **富文本与图片**：精简 TipTap 编辑器（H2/H3、粗斜下划线删除线、文字颜色、对齐、列表、引用、代码块、分隔线、链接、图片）；正文保存校验后的 JSON 并由服务端渲染安全 HTML；封面/正文图走 storage 服务端 `Put`（≤5MB、jpeg/png/webp/gif、声明 MIME 与文件头双校验、禁 SVG），上传记录落 `file_url/completed_at`。
- **内容管理端与公开面**：内容管理菜单 + 文章/分类页面 + 6 个权限码 + 16 条管理端 API；公开只读 API `GET /client/v1/articles`、`GET /client/v1/articles/{id}`、`GET /client/v1/article-categories`；公开读限流 `content_public_read`（300 次/分钟/IP）。
- **内容多机集成**：Manifest `scaling.mode: stateless` 与 `state.cache.entities` 声明；公开分类树/文章列表/文章详情接入 Cache 平面（`shared` L2 Redis + generation 失效）；公开可见性以 DB 时钟为准；跨节点并发由 PG advisory lock/乐观锁、Redis 限流与共享对象存储保障；双实例 `topology=multi` 验证通过。
- **内容配置与契约**：`content.enabled`（默认 `false`，旧配置升级不意外启动），加入 `standard`/`full` Profile；状态码 `21400-21402`；迁移 `11400/11401/12400-12403/12900/12901` 与 RBAC 种子 `12575`；Manifest 支持 `soft_delete` 声明。
- **WS 业务消息格式与发布端口**：`realtime.Publisher`（单机本地/多机 Redis 广播）与统一 `BusinessMessage` 信封（`kind/id/data/ref`）；内置 `message.notice.created`、`message.todo.created|updated`、`message.chat.message.created`、`realtime.command.invoke`，下游可按 `<module>.<event>` 自定义扩展；发布校验 kind/data/帧大小并保留频道 ACL。
- **消息中心**：扩展 `message` 模块（不新增模块）新增通知/待办/1:1 聊天子域与持久化表、`message.Notice/Todo/Chat` 端口、admin/client HTTP API 与 RBAC 权限；聊天支持管理员↔管理员、管理员↔用户，消息 `client_msg_id` 幂等、会话内 `seq` 事务分配、已读游标单调推进；通知/待办创建幂等、待办状态机与乐观锁。
- **admin 消息中心 UI**：恢复右上角通知图标（待办/通知/聊天三 tabs、合计未读 badge）；通知点击跳转内容文章、待办完成/取消、聊天会话面板实时收发/未读/已读；WS 断线重连后 HTTP 补齐状态。
- **消息中心多机**：`realtime.Publisher` 跨节点广播与 WS 连接归属节点验证；消息中心表/迁移 `11185–11189`、索引 `12185–12189`、RBAC 种子 `12576`；能力 `message.notice/todo/chat` 与 `realtime.Publisher` 接入 `standard`/`full` Profile。

### Changed

- 内容列表查询不再读取 `content_doc`，正文仅详情读取，降低 DB IO 与共享缓存体积。
- **文档**：新增 [内容模块指南](docs/guide/content-module.md) 与 [WS 业务消息与消息中心指南](docs/guide/ws-message-center.md)；同步更新 README、HTTP/WS 客户端接入、下游开发指南、能力/命名/安全/WS 协议、启动与部署手册及 OpenAPI 契约规模说明（admin 104/139、client 20/21）。
- **契约与门禁**：OpenAPI `servers` 统一为 `- url: /`（paths 已含面前缀）；`check-openapi` 改以上一发布 tag 为基线并解析 `go env GOPATH/bin`；新增 `check-openapi-gen`（swag 重生成逐字节一致性）与 `check-vue-tsc` 入 `run.mjs`；删除从不执行的 GitHub 工作流。
- **精简与一致性**：删除 `cmd/migrate-v1-v2` 与 `internal/modules/note` 示例模块；删除已确认零引用 Go 导出与前端死文件/无效 env（约 435 行）；退避统一到 `cenkalti/backoff/v5`（刷新重试、网关初始装载、广播重连、outbox 行级退避）；`cmd/netyadmin` 的 `run()` 拆分为 runtime/admin_routes/shutdown + `moduleSet` 返回结构体与 WS surface 构造函数；admin 开启 `@typescript-eslint/no-explicit-any: error` 并清理全部 any；admin 包元数据修正为 Apache-2.0 / NetyAdmin 仓库。

### Fixed

- **内容**：兼容 TipTap 默认链接/图片属性（`target/rel/class/title`、`width/height`）；发布/下线/置顶等动作响应不再清空编辑区正文；标题颜色默认固定近黑色 `#303133`；分类文章数口径包含回收站，与删除保护一致。
- WS 客户端对终态关闭码（1008/4006/4007）停止重连，修复连接失败后的重连双触发与退避唤醒。
- **安全与稳定性加固**：管理员重置密码/禁用/删除超管守卫与并发序列化；RBAC 角色命名空间隔离防管理员 ID 冒充、API 路径白名单与自改角色拒绝；用户/管理员 PII 字段应用层加密 + 手机号盲索引（`NETYADMIN_PII_KEY`）；账号维度登录失败锁定（fail-closed）；网关应用停用/组停用级联失效 WS（4007）与 ticket 复核；存储默认配置规则与配置变更广播失效各节点驱动缓存；WS 面分区投递/意图码/连接与发布上限；聊天历史改 `before_seq` 游标分页与目录批量查询；日志脱敏覆盖任意类型值与键名黑名单；内核调度分片认领/周期清理、bus 迟到结果等待、进程内限流固定窗口+淘汰；状态码/参数错误映射、登录审计元数据与公开面内容可见性修复。
- **网关 WS 与前端契约修正**：网关 WS 频道格式/授权/ticket 复核/断连级联统一按 AppKey（edge HMAC Principal.ID）解析应用快照（修复按 AppID 查快照导致 ws.channel.* scope 判定恒拒）；admin 角色授权 API 树与 API 权限页按后端数组契约加载（`/admin/v1/apis`），OpenAPI 描述同步配置 PUT 为 upsert 语义。
- **admin 前端稳定性**：WS 客户端 ticket/重连/终态结算竞态修复；消息中心 summary 单飞、列表请求序号、帧合并去抖、会话切换守卫与权限按钮；内容编辑器基线脏检查、离开确认与加载失败关闭；富文本链接/图片 URL 白名单（镜像后端允许集）。

### Security

- Go 工具链要求提升到 `1.26.12+`；`golang.org/x/net` 升级到 `v0.64.0`、`quic-go` 升级到 `v0.59.1`；`govulncheck ./...` 当前无可达漏洞。

## [2.2.2] - 2026-12-16

### Fixed

- **独立单二进制部署根修**：内置模块 `module.yaml` 经各模块 `//go:embed module.yaml`（`ManifestYAML()`）+ `module.ParseManifest` 编译入二进制；修复发布二进制按部署手册在 `/opt/netyadmin` 独立工作目录运行时不依赖源码目录（此前读取相对路径 `internal/modules/*/module.yaml` 启动失败）。脚手架与下游装配文档同步改为 `reg(mod, <name>.ManifestYAML())`。
- **能力/Profile 审计收口**：未登记能力 ID 在 legacy/`CapabilityEnabled` 下 fail-closed（不再恒 true 掩盖拼写错误）；组合根统一使用 `Plan.ModuleEnabled/CapabilityEnabled/AnyCapabilityEnabled`；`full` profile 的 users/realtime 配置前提写入规范与配置样例。
- **消息服务空仓保护**：`Resend`/`Records` 未接线 repo 时返回 `ErrNotReady`（与 Send/模板面一致，不再 nil panic）；网关 edge 鉴权注释对齐实际执行顺序。
- 全量回归通过：`scripts/ci/run.mjs` 23/23（本地 openapi 跳过）、`go test -race -count=1 -p 1 ./...`（含测试库）、全新库迁移/测试、admin `build:pro`、独立目录 lean/standard/full profile 启动与能力路由烟测。

## [2.2.1] - 2026-12-16

### Fixed

- **能力/Profile 运行期能力门禁补齐**：`Plan.CapabilityEnabled/AnyCapabilityEnabled` 驱动组合根与模块子面门禁——`gw`（control/observe/quota/ws/stats）、`storage`（upload/download）、`message`（send/inbox）、`realtime`（core/gateway.ws）、`scheduler`（worker）按能力装配端口/路由/SMTP 配置消费/Job/worker；未选任何能力的可选模块不构造；`lean` profile 显式选择 `scheduler.worker`；`clientapi` 缺网关运行时能力启动期 fail-closed；`check-profile-matrix` 支持内联与块状能力列表解析。
- **消息重发并发 CAS**：新增 `message_send_records.resend_of` 与在途部分唯一索引（迁移 `11184`/`12181`/`12684`）——同一原记录存在在途/可自动重试重发时并发重发返回 409，前一条终态后允许串行再次重发。
- **CI 真库集成**：GitHub Actions 原生启动 PostgreSQL（不使用 docker）并设置 `TEST_DATABASE_DSN`，确保 `go test -race` 执行真实迁移与事务集成用例。

## [2.2.0] - 2026-12-16

第三个正式版：审计整改（安全会话链/RBAC/网关/存储/消息/平台设施/Profile 能力运行时）+ admin 现代化 + 迁移与发布容量修复。

### Fixed

- **安全与会话链根修**：WS 连接/频道表锁序与并发快照；`must_change_password` 服务端强制（受限路径白名单）+ 首登强制改密前端流程；Refresh 复用同一会话链、登出按 `sid` 吊销整条会话（access 立即失效）并清理过期会话/refresh 行；改密旧密码错误映射 10002；管理端 401 仅 token 类错误触发 refresh。
- **RBAC**：角色/菜单/API 状态缺省保留（防编辑静默失活）；通配 API/超管授权写保护与授权目标存在性校验；禁用角色/API 不再进入权限与路由树；菜单 `module` 字段落库；权限种子路径漂移修复迁移 `12574`；`check-rbac-perms` 扩展为路由 method+path+act 三元组门禁；菜单管理页补所属模块字段、角色授权抽屉失败不清空。
- **网关/存储/消息**：网关 API 路径 `{param}` 模板匹配（`/messages/inbox/{id}/read`）；`X-NA-Edge-Passed` 改为进程内随机令牌（防环回反代伪造）；存储 complete 校验对象大小 + 文件头 MIME 嗅探 + 幂等计数；client 下载校验上传者归属/完成态（业务走 `DownloadService`）；message 引入 `sending` 租约态防 worker/RetryJob 并发双投、SMTP DATA 成功后 QUIT 失败不再重投、发送日志收件人脱敏。
- **平台设施**：cache generation 快照并发写锁；audit flush 失败保留重试 + DB Sink `ON CONFLICT DO NOTHING` 幂等；scheduler 移除全局信号量双重占用死锁并支持 manual trigger 注册；shutdown 不再首错跳过清理且错误传播非零退出、排空钩子与 shutdown 预算拆分；db-connect 启动钩子超时放宽；outbox 瞬态失败无限退避重试、仅毒错误立即 DLQ；multi 选主统一 PG advisory（防双主）；`redisx` `MaxRetries=-1` 真正禁用隐藏重试；`require_https` 缺头 fail-closed；WS 发布-only 频道状态有界回收；V1→V2 迁移空邮箱不误合并、上传记录孤儿 config 过滤、verify 空映射判失败、回滚先恢复到临时库再切换、迁移 advisory lock。
- **能力/Profile 运行时消费者**：`deployment.profile/modules/capabilities` 解析（契约生成 Go 目录镜像）；模块/接入面按 Profile 门禁、能力 provider/requires/端口启动期校验、可选依赖缺失 `noop_ports` 诊断；Manifest 端口与 `Services.Expose` 对偶门禁；修复 profiles 契约漂移（standard 移除无 users 依赖的 `message.inbox`，补 `storage.download`；lean 补 `scheduler/ops`；gw.stats 端口登记）。
- 文档/脚本卫生：移除失效 `scripts/bench` 引用与 bench workflow，新增 `scripts/README.md` 台账。
- **二轮审计回归**：JWT 吊销 jti+sid 单次查询（Redis Lua / DB 单查询；single+DB 回退在 Redis 恢复后仍核对 DB 副本，已登出 token/会话不复活；sid 吊销 TTL 覆盖 AccessTTL）；storage 过期清理驱动层 S3 MultiDelete 批量删除 + 分块并发，先 CAS 抢占再删对象（防与 complete 竞态误删），删除失败回滚 pending，complete 未配置 allowed_types 不读取对象头，存储配置 status 缺省保留/显式校验；message sending 状态回写 CAS 防旧租约覆盖、重发拒绝仍可自动重试的 failed、backlog 指标纳入过期 sending、迁移 down 回落 sending；migrate-v1-v2 迁移/回滚统一维护库 advisory lock；本地限流多窗口清扫隔离；cache generation 淘汰旧 L2 结果回写竞态；identity manifest 补登 admin_refresh_tokens。

## [2.1.0] - 2026-12-07

第二个正式版：admin 观测页 / SMTP 邮件设置 / storage 下载 URL / 菜单-模块一致性 / 多机与配置生效性修复。

### Added

- **storage 对象下载 URL（presigned GET）**：`StorageDriver.PresignGet/Stat` + `storage.DownloadService` 端口（下游服务端签发短时下载 URL）+ client 端点 `POST /client/v1/storage/download-url`（authn；`expires_in` 夹在 30s..配置上限，默认 300s；`storage.download_prefixes` 可选前缀白名单；对象存在性校验）——免公开读桶，业务归属/授权由调用方决定。
- **admin 邮件设置（SMTP 运行期配置）**：系统管理 → 邮件设置页，读取/保存/重置 SMTP 参数并发送测试邮件；存储走 configcenter（版本/历史/回滚/操作审计复用），保存后经广播热更到各节点（重建 SMTP 驱动，无需重启）；启动期 `message.smtp` 为回退默认值；**密码恒为 env-only（`NETYADMIN_MESSAGE_SMTP_PASSWORD`），不入库不回显**；权限码 `admin.settings.smtp.view/operate` 随迁移种子交付。
- **admin 观测页**（运维 → 可观测）：指标概览（HTTP 5xx/QPS/p95、Bus/Scheduler 死信、Outbox 积压、Realtime 连接、Message 队列/待发/失败、状态模式）+ 阈值告警条 + 指标浏览器（含下游自注册 `na_*`）；权限码 `admin.observability.view` 随迁移种子交付，无外部 Prometheus/Grafana 依赖；`/metrics` 保持可被外部采集。
- `kernel.Metrics` 端口：`*observability.Metrics` 经 Registry Expose，模块与下游业务指标统一 `Register(collector)` 到共享 registry（与 `/metrics`、观测页同源）；配套 `Snapshot()`（族投影）、`Summarize()`（概览）、`Evaluate()`（阈值评估）。
- message 发送链路指标：`na_message_queue_depth`、`na_message_pending_records{channel}`（scrape 时查库，走 `(channel,status)` 索引）、`na_message_send_failed_total{channel}`。
- `config.observability.alerts`：观测页阈值覆盖（默认集见可观测契约 §6；未知键启动告警）。
- `message.Templates` 端口（模板自举）：下游模块可幂等声明自己的通知模板（`Ensure` 按 code 唯一、多副本冲突自动收敛、通道不符 fail-loud），配合 `message.Sender` 完成邮箱/短信验证码等链路，无需管理端预建模板；管理端对模板的编辑与禁用保持权威。
- `message/api` 错误哨兵与常量：`ErrTemplateNotFound/ErrTemplateDisabled/ErrTemplateSpecInvalid/ErrTemplateCodeInvalid/ErrTemplateConflict/ErrNoActiveDriver/ErrNotReady`（下游 `errors.Is` 判定，不依赖 domain 包、不匹配错误文本）、`TemplateStatusEnabled/Disabled`、`ChannelEmail/ChannelSms`。

### Fixed

- admin 前端现代化与登录交互修复：Enter 提交改为表单级 IME 安全处理（修复验证码框回车重复提交、焦点在重置/登录按钮时回车误触登录）、登录表单补齐 `autocomplete` 语义（浏览器密码回填/保存恢复）、菜单树深拷贝改用 `structuredClone`、滚动条改用标准 `scrollbar-color/scrollbar-width`、手动 DOM 监听收拢到 VueUse、外链窗口统一 `noopener,noreferrer`；删除模板遗留的无引用 hooks。
- 网关种子补登 storage 下载端点：新增迁移 `12755_gw_apis_storage_download_seed`（幂等）登记 `POST /client/v1/storage/download-url` 并绑定 `storage_rw` scope（该组 3 API）——新库迁移后经网关调用不再 18401；已执行旧迁移未修改（checksum 纪律），dev 手工登记的环境同样兼容（按 method+path 解析实际 id 绑定）。
- `redis.db` 配置从未生效：全部 Redis 客户端（coordination/cache L2/session/bus/captcha/realtime）此前只接收地址、固定落 DB 0。现统一经 `kernel/state/redisx.New(addr, db)` 构造（六处内联 Options 收拢为唯一入口），越界（<0 或 >15）启动 fail-fast；诊断 `state` 显示 db/prefix。
  - **下游升级说明（构造签名变更）**：`coordination.NewRedisClient(addr, db)`、`cache.NewL2RedisClient(addr, db)`、`session.NewRedisClient(addr, db)`、`bus.NewRedisFace(addr, db)`（新增 `bus.Options.RedisDB`）、`captcha.Options.RedisDB`、`realtime.New(..., redisAddr, redisDB, ...)`、`identity.New(..., redisAddr, redisDB, ...)`；自建 Redis 客户端请改用 `redisx.New(addr, db)`。
- 模块开关与菜单一致性：`rbac_menus` 新增 `module` 列（空=常显），`route-tree` 按装配事实源（已启用模块）过滤——`users/message/storage` 关闭时对应菜单不再以死链接出现（此前默认 `users.enabled=false` 仍显示「C 端用户」）；空目录自动剪除；菜单管理页展示所属模块。
- 多机观测：全部指标（含下游 `Register` 的自定义 collector）注入 `node_id` ConstLabel（multi-node-scaling §8），`/metrics` 可按节点区分；观测页标明当前节点与数据作用域（「本节点」/「集群」），避免把单节点队列/失败数误当集群值。
- 观测面健壮性：请求时长 p95 落在 histogram 的 `+Inf` 桶或桶上界含 `+Inf` 时不再产生 `+Inf`（会被 JSON 拒绝导致端点空响应）——桶投影过滤非有限上界、p95 饱和为最大有限桶；`observability.alerts` 拒绝 NaN/Inf 阈值。
- identity 会话指标接线：此前 AttachDB 自建第二个 Metrics 实例，`na_session_*` 永远不出现在 `/metrics`/观测页；现使用共享实例。
- 观测页：自动刷新同时覆盖概览与指标浏览器（`v-loading` 不闪烁）；`na_message_pending_records` 采集带 15s 结果缓存（scrape 高频不放大 DB 压力）；阈值未知键改为启动期告警（与部署角色无关，`role=core` 也可见）。
- `message` 模板名称改为不可变业务键：管理端拒绝改名（409）——此前改名会让下游 `Ensure` 按原 code 静默新建第二行，破坏「按 code 唯一」契约；管理端编辑页名称栏在编辑态只读。
- `message` 模块：模板/发送记录「不存在」此前由适配器私有哨兵返回，与领域哨兵不匹配，管理面映射为内部错误；现按统一信封 404 返回（`errors.Is(domain.ErrTemplateNotFound/ErrRecordNotFound)` 生效）。模板更新撞唯一约束同样由 500 归正为 409。
- 配置生效性：`server.trusted_proxies`（反向代理 `X-Forwarded-For` 信任面）与 `log.compress`（轮转备份 gzip）此前解析后未接入运行组件，YAML 设值静默无效。现按配置生效；反代/负载均衡部署必须登记信任 CIDR，否则审计记录、登录限流与网关 IPAC/配额按代理 IP 判定（`deploy/config.example.yaml`、启动手册与安全基线已补说明）。

## [2.0.0] - 2026-11-22

首个正式版：可二次开发的 Go 管理后台基座（模块化单体）。

### Added

**基座与模块契约**

- 分层架构：`kernel ← platform/business ← edges` 单向依赖；模块经 Manifest / Port / Event / Job / Hook / Migration 契约装配，可按配置启用/停用。
- 模块脚手架：`node scripts/scaffold/new-module.mjs` 生成 Manifest、装配骨架、api 封装与分层目录。
- 部署形态：单机 all-in-one、按 role（all/core/admin）过滤接入面拆分、多副本水平扩展；模块声明 `scaling.mode`（stateless/leader/sharded/stateful）。
- 迁移体系：5 位号段、checksum 校验、schema/seed 分离、每 up 对称 down；下游使用独立号段与 `contracts/*.local.yaml` 登记，不修改基座契约。

**认证、权限与管理端**

- 管理员登录（英数验证码）、JWT 轮换与吊销（token_version）、首启随机密码、忘记密码重置命令。
- RBAC：角色 / 菜单 / API / 按钮四级权限，动态路由，策略热更广播；权限种子随模块迁移交付。
- Vue 3 + Vite + TS 管理端：登录、系统管理、开放平台、任务中心等页面；生产由后端同源服务。

**平台服务**

- 配置中心：动态键值、历史与回滚、Bus 热更广播。
- 审计：管理端操作写 `operation_logs`，可查询/保留/导出，默认 180 天保留清理。
- 存储：S3 兼容 presigned 直传 + HMAC 完整性防伪，支持 COS 等虚拟主机寻址服务。
- 消息：站内信 + 邮件（SMTP）/短信（log 驱动）+ 模板；驱动可替换。
- 实时推送：WebSocket 三面（admin/client/gateway），一次性 ticket 握手、频道两级 ACL、心跳/背压/限流全配置化。
- 开放平台网关：应用（AppKey + AES-256-GCM AppSecret）、scope 组、API 登记、IP 组集、配额、HMAC-SHA256 验签、进程内转发、调用统计、WS ticket 下发。

**内核设施**

- Cache：L1（进程内）+ L2（Redis），entity class 声明制，generation 跨节点失效，PII 实体 L2 加密，命中率/QPS 自动降级。
- Bus：Local / Broadcast / Cluster 三种投递语义 + 事务内发件箱（outbox）。
- 会话与协调：外置 JWT 会话、分布式锁、选主、幂等键、计数器、策略限流。
- 调度：cron/interval Job，集群选主去重，可选跨节点互斥与幂等窗口。
- 传输：统一信封、分页、绑定、权限中间件、六段请求 Hook、安全响应头、CORS、限流。
- 可观测：Prometheus 指标、OpenTelemetry 追踪（可选）、存活/就绪/诊断端点。
- 日志：`logs/<日期>/<module>_<type>.log` 文件化（app/access/error/security/audit），动态级别开关，脱敏。

**契约与文档**

- OpenAPI 3.1 三面契约（admin / client / gateway），由代码注解生成并在 CI 做破坏性 diff。
- 5 位状态码、命名空间、能力目录、Profile、状态策略、迁移号段的单一事实源与生成常量。
- 下游文档体系：下游入口索引、开发指南、AI 开发规则、网关签名契约、部署说明、API 契约说明。

**许可**

- Apache License 2.0。

### Changed

- 架构与约定变化：移除字典体系；统一 5 位字符串状态码与 `{code, message_key, data}` 信封；管理端统一路径前缀 `/admin/v1`；配置改为 YAML + 显式环境变量映射 + env-only 密钥；前端改为 Vue 3 + Element Plus。
- 运行期配置以 `config.yaml` 为基线，密钥（DB 密码、网关加密钥、SMTP 密码、存储盐、Cache L2 密钥）只经环境变量注入。
- 部署不使用容器编排：PostgreSQL/Redis/对象存储均为外部独立服务。

### Fixed

- 首个正式版，无对 2.0.0 自身的修复记录。

### Security

- 密钥分层：敏感项仅 env 注入；生产缺 JWT 密钥文件、占位 DB 密码、非法网关加密钥均拒绝启动（fail-closed）。
- 登录验证码一次性消费（Redis GETDEL，多节点一致）；登录失败与限流策略 fail-closed。
- 网关 AppSecret AES-256-GCM 存储，HMAC-SHA256 验签 + nonce 防重放 + 时间窗 + 配额 + IP 组集。
- WS ticket 单次使用、短 TTL、绑定 surface 与身份；订阅与消息两级 ACL。
- 安全响应头基线（nosniff / DENY / Referrer-Policy）恒发；HSTS 仅生产；CSP 默认 Report-Only，可配置强制。
- 日志与导出脱敏；运行/错误日志不写业务 DB。

### 升级说明

- v2.0.0 为首次发布，无历史版本升级动作；新部署按 [README 快速开始](README.md#快速开始5-分钟) 或 [deploy/README.md](deploy/README.md) 执行。
- 后续版本在此文件记录破坏性变更与升级步骤；发布 tag 即契约（`contracts/`）快照。

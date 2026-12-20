# 能力选择与可选集成规范（V2）

> 版本：v1.0 · 2026-11-11
> 目标：项目/模块创建时可选择集成哪些能力；不用的能力零运行时开销；依赖显式、fail-fast、可诊断；下游可扩展。
> 单一事实源：`contracts/capabilities.yaml`（能力目录）与 `contracts/profiles.yaml`（预设组合）。

---

## 1. 为什么不用"布尔开关"

如果一个模块里塞 `enable_gateway`、`enable_cdn`、`enable_monitor` 等布尔开关，会迅速变成 flag 泥潭：依赖关系不清、组合爆炸、关闭不彻底、性能收益无法验证。

V2 用**能力（Capability）**建模：

- 能力 = 可独立选择、可验证、有 owner、有端口、有成本声明的功能单元。
- 大能力做成独立模块（如 `cdn`、`gateway-observe`）；小能力作为模块内的 capability（如 `gateway.ws`）。
- 选择能力 = 启用对应模块/特性 + 解析依赖 + 绑定端口；关闭 = 不启动、不注册、不链接重适配器。

---

## 2. 概念

| 概念 | 定义 |
|------|------|
| Module | 可独立部署的功能单元（Manifest 声明） |
| Capability | 可选择的能力（ID、provider、requires、ports、cost、default） |
| Profile | 能力/模块的预设组合（lean/standard/full/custom） |
| Feature | 模块内与模块同生命周期的子能力（仅少量使用） |
| Binding | 端口绑定：`local`（同进程）或 `remote`（内部 RPC） |
| Required | 必需依赖：缺失则启动失败 |
| Optional | 可选依赖：缺失则使用 no-op 适配器 |

---

## 3. 选择层级

| 层级 | 机制 | 示例 |
|------|------|------|
| 项目级 | profile + modules enabled/disabled | `profile: lean` |
| 模块级 | `depends_on` / `optional_depends_on` | storage 可选依赖 cdn |
| 能力级 | `capabilities` 列表 | `gateway.observe`、`cdn` |
| 特性级 | 模块 `features`（少量） | `gateway.features.ws=false` |

> 优先用"能力"表达选择；`features` 只用于同一生命周期内的轻量子功能，避免把大能力塞进布尔开关。

---

## 4. 能力目录

`contracts/capabilities.yaml` 字段：

```yaml
capabilities:
  gateway.observe:
    provider: gw
    kind: observability          # platform | observability | transport | integration
    requires: [gw]               # 模块或能力 ID
    ports: [gw.Governance]       # 提供哪些端口
    default: true
    cost: { goroutines: 1, connections: 0, memory_mb: 8 } # 登记/规划字段（运行时镜像不消费）
    since: "2.0.0"
```

要求：

- 每个能力必须有 provider、kind、requires、ports、default；`cost`/`build_tags`/`since`/`note` 为登记与规划字段。
- 运行时镜像（`internal/kernel/capability/catalog_gen.go`，由 `scripts/gen/capabilities.mjs` 从两份契约生成）只消费 provider/kind/requires/ports/default；成本估算 CLI 与编译期 `build_tags` 裁剪当前未实现（无消费者，不为它们增加运行时字段）。
- 能力 ID 全局唯一；`kind` 决定它在架构中的位置。

---

## 5. 预设 Profile

`contracts/profiles.yaml`：

```yaml
profiles:
  lean:
    description: "最小管理端：登录/RBAC/配置/审计"
    modules: [identity, rbac, configcenter, audit, scheduler, adminapi, ops]
    capabilities:
      - scheduler.worker
  standard:
    description: "标准后台：+ IPAC/存储/消息/内容/网关治理/任务（content 需 config content.enabled=true）"
    modules: [identity, rbac, configcenter, audit, storage, message, content, gw, scheduler, adminapi, clientapi, ops]
    capabilities:
      - gateway.control
      - gateway.observe
      - gateway.quota
      - gw.stats
      - storage.upload
      - storage.download
      - message.send
      - message.notice
      - message.todo
      - scheduler.worker
  full:
    description: "全量：+ users 演示/实时/WS/CDN（需 config users.enabled=true、realtime.enabled=true 且 content.enabled=true）"
    modules: [identity, rbac, configcenter, audit, storage, message, content, users, realtime, gw, scheduler, adminapi, clientapi, ops]
    capabilities:
      - gateway.control
      - gateway.observe
      - gateway.quota
      - gateway.ws
      - message.send
      - message.inbox
      - message.notice
      - message.todo
      - message.chat
      - gw.stats
      - storage.upload
      - storage.download
      - realtime.core
      - scheduler.worker
  custom:
    description: "空模板，由 deployment.yaml 显式列出"
    modules: []
    capabilities: []
```

- Profile 只是默认值；`deployment.yaml` 的 `modules` / `capabilities` 非空时覆盖其预设（实际契约以 `contracts/profiles.yaml` 为准）。
- 下游可定义自己的 profile，但必须引用已登记的能力 ID。
- 模块 config 开关仍独立生效：Profile 选中模块被 `config` 关闭（如 `full` 的 `users.enabled`/`realtime.enabled`/`content.enabled`）时，对应模块能力不装配/由 `ApplyModuleAvailability` 与端口校验兜底；使用 `full` 需显式启用 users、realtime，启用内容模块需 `content.enabled=true` 且 `storage.enabled=true`（`storage.upload` 已选）。
- 关键增量：`message.notice`/`message.todo` 在 `standard` 已选（无 realtime，仅落库+HTTP）；`full` 额外提供 `message.chat` + `realtime.core`/`gateway.ws`（`realtime.Publisher` 端口随之暴露）。`standard` 含 `content` 模块但默认 `content.enabled=false`，需显式打开。

---

## 6. 创建时选择（Scaffold；CLI 后置）

```bash
# 未来 CLI 示例；MVP 用模板/脚本
# 新建项目
netyadmin new myservice --profile lean \
  --with gateway.control,gateway.observe,cdn

# 新建模块
netyadmin module new order \
  --requires identity,storage \
  --optional cdn,gateway.observe
```

生成：

- `deployment.yaml`（modules/capabilities/bindings）
- 模块骨架（api/domain/application/adapters）
- Manifest（含 `capabilities` 与 `optional_depends_on`）
- 迁移目录、契约测试、no-op 适配器（可选依赖）
- 文档片段（能力清单、资源估算）

---

## 7. 运行时解析（已落地：kernel/capability）

启动顺序：

1. 读 `deployment.profile`（空=legacy 兼容模式，沿用 `users/message/storage/content/realtime` 模块开关与既有装配；非空=profile 模式）；`deployment.modules` / `deployment.capabilities` 非空时覆盖 Profile 预设。
2. `capability.Resolve` 校验：Profile/能力 ID 必须存在于生成镜像（`scripts/gen/capabilities.mjs` ← `contracts/*.yaml`）；模块名必须在白名单（基座模块、接入面 `adminapi/clientapi/ops`、内核常驻 `scheduler` 或能力目录 provider）内，未知模块 fail-fast；核心模块 `identity/rbac/configcenter/audit/adminapi` 必选；能力 `provider` 与 `requires`（能力或模块）必须在模块集合内；`clientapi` 依赖 `gw`。任一缺失启动 fail-fast 并输出依赖链。
3. 模块装配按解析后的模块集合与能力集合双重门禁：profile 未选的 `gw/realtime/message/storage/content/users` 不构造、不注册（零路由/Job/goroutine/连接）；`adminapi/clientapi/ops` 接入面同样受 Profile 门禁；可选模块的任一能力未选中时对应接入面/端口/Job/worker 不装配（`gw`→`gateway.control/observe/quota/ws` 与 `gw.stats`；`storage`→`storage.upload/download`（含下游 `storage.cdn` 的端口声明）；`message`→`message.send/inbox/notice/todo/chat`；`realtime`→`realtime.core`（端口 `Hub`/`Publisher`）与 `gateway.ws`（端口 `Hub`/`Publisher`）；`scheduler`→`scheduler.worker`）。`content` 模块按 `content.enabled` 与 `storage.upload` 可用性装配，未启用零路由/零缓存注册。
4. 装配完成后 `ApplyModuleAvailability` 复核实际启动模块（config 关闭模块视为不可用）并校验选中能力 provider/依赖；`ValidatePorts` 校验能力声明端口均已 `Services.Expose`（防 Manifest/契约漂移）。
5. 可选依赖 `manifest.optional_depends_on` 缺失模块进入 `noop_ports` 诊断清单（能力目录中该 provider 声明端口）；必需依赖缺失不做 no-op，直接失败。`message.optional_depends_on: [realtime]`——realtime 未启用时 `message` 仍可装配并落库，仅跳过 WS 推送。
6. 诊断端点 `/admin/v1/system/diagnostics/capabilities` 输出 `mode/profile/modules/capabilities(启用/reason)/optional_missing/noop_ports`。

诊断输出形状：

```json
{
  "mode": "profile",
  "profile": "lean",
  "modules": ["identity", "rbac", "configcenter", "audit", "scheduler", "adminapi", "ops"],
  "capabilities": [
    {"id": "gateway.observe", "provider": "gw", "kind": "observability", "enabled": false, "reason": "not-selected"},
    {"id": "scheduler.worker", "provider": "scheduler", "kind": "platform", "enabled": true}
  ],
  "optional_missing": [],
  "noop_ports": []
}
```

规则：

- **Required 缺失必须 fail-fast**，不得静默 no-op。
- Optional 缺失进入诊断 `noop_ports`；不得伪装成已启用能力。
- 关闭的模块不得注册路由/Job/Hook/监听/goroutine/连接。
- 关闭的能力不得暴露对应端口/路由/Job/worker（`Plan.CapabilityEnabled` 驱动组合根与模块子面门禁）；未选任何能力的可选模块不构造。

---

## 8. 禁用语义矩阵

| 层级 | 机制 | 行为 | 适用 |
|------|------|------|------|
| 编译期 | build tag | 代码不编译；API 不存在 | 重适配器（Kafka/CDN SDK/云厂商 SDK） |
| 部署期 | 模块/能力未启用 | 不初始化、不注册、不监听 | 绝大多数能力 |
| 展示面 | 模块未启用 | 菜单按 `rbac_menus.module` 过滤（RouteTree 服务端过滤；空=常显）；消息中心按 `summary.available` 隐藏不可用 tab | 状态/观测/消息/消息中心/内容/存储/用户页面 |
| 运行期 | feature flag | 仅切换轻量行为，不释放已初始化资源 | 灰度、降级、实验 |

规则：

- 重资源（连接池、监听、后台 goroutine）必须在部署期决定；运行期 flag 不得用于开关它们。
- 运行期 flag 变更为轻量路径（如采样率、消息大小限制），可热更新。
- 三种层级不能混用语义；文档必须标明能力属于哪一层。

---

## 9. 性能保证

- 禁用模块/能力：0 goroutine、0 连接、0 监听、0 定时器。
- 重适配器：build tag 排除，默认二进制不链接。
- 可选客户端：懒初始化；首次调用才建连接。
- 启动自检：诊断端点列出 active/noop/disabled；CI 断言 lean profile 的 goroutine/连接基线。

---

## 10. 测试

- **Profile 矩阵**：CI 至少构建并跑 smoke：`lean`、`standard`、`full`。
- **能力组合**：关键能力做 pairwise 组合测试（如 gateway.control × cdn）。
- **no-op 适配器**：可选依赖缺失时，业务路径返回定义好的降级结果。
- **诊断测试**：启用/禁用/远程绑定三种状态的输出。
- **性能基线**：lean profile 启动后无多余 goroutine/连接。

---

## 11. 治理

- 能力必须登记在 `contracts/capabilities.yaml`；未登记不得在代码中使用。
- 每个能力有 owner、since、deprecation 策略。
- Manifest 只能引用已登记的能力 ID；CI 校验。
- 能力变更（语义/默认值/成本）走契约评审。
- 文档从目录生成，避免手写漂移。

---

## 12. 示例：网关与 CDN

### 网关

| 能力 | 说明 | 默认 |
|------|------|------|
| `gateway.control` | App/Scope/API/配额治理 | true（依赖 `gw`） |
| `gateway.observe` | 访问日志、指标、追踪 | true（依赖 `gw`） |
| `gateway.quota` | 配额/限流策略 | true（依赖 `gw`） |
| `gateway.ws` | WebSocket 入口 | true（依赖 `realtime` + `gw`） |
| `gw.stats` | 网关调用统计 | true（依赖 `gw`） |

- 业务模块需要网关用量统计：`optional_depends_on: [gw]`（或经能力端口消费）；未启用时返回空统计。
- 选中能力但缺 provider/requires 模块时启动期 `Resolve`/`ApplyModuleAvailability` fail-fast（例如 `gateway.ws` 缺 `realtime`）。

### 消息中心与内容

| 能力 | 说明 | 依赖 / 端口 |
|------|------|-------------|
| `message.notice` | 持久化通知（已读/未读、幂等 `dedupe_key`，WS 可选） | requires `message`；port `message.Notice` |
| `message.todo` | 持久化待办（`open→done/cancelled` 状态机、版本 CAS、幂等） | requires `message`；port `message.Todo` |
| `message.chat` | 1:1 聊天（管理员↔管理员、管理员↔用户；`client_msg_id` 幂等） | requires `message,users`；port `message.Chat` |
| `realtime.core` / `gateway.ws` | WS 接入面 + 服务端业务消息发布 | provider `realtime`；ports `realtime.Hub`、`realtime.Publisher` |

- 内容模块 `content` 不是能力目录条目，按模块开关 `content.enabled` + `storage.upload` 可用性装配（`standard`/`full` Profile 的 modules 已包含）；详细约束见 [内容模块指南](../guide/content-module.md)。
- `message.notice`/`todo` 与 `message.chat` 独立启停：admin 消息中心接口按能力门控，frontend tab 按 summary `available` 隐藏；未选任何能力不装配对应 Port/路由。

### CDN（下游扩展预留）

| 能力 | 说明 | 默认 |
|------|------|------|
| `cdn.purge` | Purge / InvalidateTag | false |
| `cdn.preload` | Preload（requires `cdn.purge`） | false |
| `cdn.sign_url` | SignURL | false |
| `storage.cdn` | storage 上传后自动 purge（requires `cdn.purge`） | false |

- 基座仓库不含 `cdn` 模块（profile 默认不选）；下游自建 provider 模块后按已登记能力 ID 启用。
- 未启用时：诊断显示 noop 端口；重适配器（Cloudflare/阿里云/腾讯云 SDK）的 build tag 裁剪未实现（见 §4）。
- `storage.cdn` 依赖 `cdn.purge`，仅选 `storage.cdn` 而不选 `cdn.purge` 会在 Resolve 阶段 fail-fast。

---

## 13. 反模式

- ❌ 一个模块里 20 个布尔开关。
- ❌ 把 required 依赖做成 optional 的 no-op（会导致"看似可用、实际不工作"）。
- ❌ 运行期 flag 控制连接池/监听器。
- ❌ 能力没有 owner/ports/cost/登记。
- ❌ 关闭模块后仍有 goroutine/路由/定时器残留。
- ❌ 下游私自定义能力 ID 而不登记。

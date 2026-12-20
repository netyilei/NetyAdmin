# 内容模块（文章与分类）使用与接入指南

> 读者：使用 NetyAdmin 基座的运营/开发人员、下游接入方与 AI 协作者。
> 适用版本：v2.3.0 起（`content` 模块）。
> 单一事实源：[`internal/modules/content/`](../../internal/modules/content/)（实现与 Manifest）、[`contracts/openapi/admin.v1.yaml`](../../contracts/openapi/admin.v1.yaml) / [`client.v1.yaml`](../../contracts/openapi/client.v1.yaml)（HTTP 契约）、[`contracts/status-codes.yaml`](../../contracts/status-codes.yaml) / [`contracts/migrations.yaml`](../../contracts/migrations.yaml)（登记）。

---

## 1. 定位与启用

`content` 是**内置业务模块**（`kind: business`，`scaling.mode: stateless`），提供一套可直接使用的文章/分类内容管理能力：

- 管理端文章管理：无限层级分类、文章生命周期、置顶、标题颜色、封面、富文本编辑、发布人快照、回收站。
- C 端公开只读 API：分类树、文章列表、文章详情；不依赖 C 端用户登录。
- 多机部署就绪：状态全部在 PostgreSQL / Redis 共享缓存 / 对象存储，进程内无常驻业务状态。

默认关闭；在 `config.yaml` 中显式启用：

```yaml
storage:
  enabled: true                 # 内容图片上传经 storage.UploadService（需 storage.upload 能力）
content:
  enabled: true                 # 默认 false；旧配置升级不会意外启用
```

启用前提：

| 项 | 要求 |
|----|------|
| 模块依赖 | `identity`（发布人资料快照）、`storage`（图片上传） |
| 能力 | `storage.upload` 能力必须可用（`message` 与 `content` 均依赖存储上传） |
| Profile | `standard` / `full` Profile 已包含 `content` 模块；Profile 未选模块时不装配、零路由零开销；但 `content.enabled` 仍须为 `true` |
| 迁移 | 已执行模块迁移（schema `11400/11401`、索引/约束 `12400–12403`、空 seed `12900/12901`；RBAC/menu seed `12575`） |
| 接入面 | 管理端需 `adminapi`；C 端公开只读需 `clientapi`（与 `users` 开关无关，`users` 关闭时仍可读） |

当前不包含：slug/SEO 字段、评论、多租户、全文检索。

---

## 2. 数据模型与迁移

模块独占表（表号段 `400–419`，`contracts/migrations.yaml`）：

| 表 | 作用 | 关键字段 / 约束 |
|----|------|----------------|
| `content_categories` | 无限层级分类（单分类模型；`parent_id` 空=根/顶级） | `id` 主键（ULID）、`parent_id`、`name`（trim 后 1–50 字）、`sort_order`（同级升序，默认 0）、`status`（`1` 启用 / `2` 停用）、`version`（乐观锁）、创建/更新审计字段；自关联外键 `ON DELETE RESTRICT`；禁止 `parent_id = id` |
| `content_articles` | 文章聚合 | `id` 主键；`category_id`（NULL=未分类，外键 `RESTRICT`）；`title`（1–200 字）；`summary`（≤500 字）；`content_doc`（校验后的 TipTap JSON）；`cover_url`；`title_color`（默认 `#303133`）；`author_id` + `author_name` 快照；`status`（`0` 草稿 / `1` 已发布 / `2` 已隐藏）；`published_at`（可空；未来时间=定时显示）；`is_pinned` + `pinned_at`；`version` 乐观锁；创建/更新审计字段；`deleted_at` 软删（回收站） |

多节点一致性：

- 分类树的父级变更/删除在事务内使用 PostgreSQL advisory lock（`content:category-tree`） + 递归 CTE 防环（[`repo.go`](../../internal/modules/content/adapters/repo.go)）。
- 分类/文章更新均以 `version` 做乐观锁（冲突返回 `10203`）；文章/分类加 `updated_at` / `updated_by` 审计字段。
- `content_articles` 声明 `soft_delete`（Manifest）；默认查询过滤 `deleted_at IS NULL`，回收站查询显式包含软删行。
- 迁移：schema `11400`（分类）、`11401`（文章）；索引 `12400`（分类同级排序）、`12401`（后台/客户端列表）、约束 `12402`（分类自关联 FK）、`12403`（文章分类 FK）；seed `12900/12901` 为空占位；RBAC/菜单种子 `12575`。

---

## 3. 分类能力

- **树形结构**：`parent_id` 为空即根分类；同级按 `sort_order ASC, id ASC` 排列；支持任意层级。
- **状态**：`status=1` 启用 / `status=2` 停用。管理端树返回全部（含停用）及所属文章计数；公开树只返回启用节点，且祖先停用会整棵子树剪除。
- **文章计数**：直接归属该分类的文章数（含回收站中的文章），与删除保护口径一致；不递归汇总子分类。
- **删除保护**：仅可删除空叶子分类；仍有子分类或文章时返回 `21401`（`details.children` / `details.articles`）。
- **防环**：更新父级时事务内加 advisory lock，校验父级存在、自身不能作为父级、不能把父级移动到自己的后代下（否则 `21400`）。
- **未分类**：文章 `category_id` 为空/`null` 表示未分类；可正常列表与公开读取。

### 管理端接口

| 方法 | 路径 | 权限码 | 说明 |
|------|------|--------|------|
| GET | `/admin/v1/article-categories` | `admin.content.categories.list` | 分类树（含停用与直接文章数） |
| POST | `/admin/v1/article-categories` | `admin.content.categories.write` | 创建分类（`name`、`parent_id`、`sort_order`；`status` 缺省=启用） |
| PUT | `/admin/v1/article-categories/{id}` | `admin.content.categories.write` | 更新分类（`version` 必填；防环/父级校验） |
| DELETE | `/admin/v1/article-categories/{id}` | `admin.content.categories.write` | 删除空叶子分类（非空 `21401`） |

---

## 4. 文章能力

### 4.1 生命周期与状态

| 状态/动作 | 语义 | 说明 |
|-----------|------|------|
| 创建 | 新建草稿（`status=0`） | 请求可带 `published_at`，但创建仍为草稿；发布人取当前管理员资料快照（`author_id`/`author_name`） |
| 更新（PUT） | 全量替换且不改变状态/发布人/置顶 | `version` 必填；已发布/隐藏文章须保留非空 `published_at`，否则状态冲突 |
| 发布（publish） | `status=1` | 幂等；`published_at` 为空时写入当前时间；若传入未来 `published_at` 则成为定时显示文章（查询时按 DB `now()` 判定，无定时任务） |
| 下线（unpublish） | `status=2`（隐藏） | 草稿不可下线；已隐藏幂等；保留 `published_at` |
| 置顶/取消（pin/unpin） | `is_pinned` + `pinned_at` | 幂等；多个置顶文章按 `pinned_at DESC` 排序 |
| 移入回收站（DELETE） | 设置 `deleted_at` | 软删除；后台默认列表不再出现，可在 `trash` 视图查看 |
| 恢复（restore） | 清除 `deleted_at` | 未删除时幂等返回 |
| 彻底删除（purge） | 物理删除 | 仅允许对回收站内文章执行；非回收站文章返回状态错误 |

说明：后台列表默认**文章时间倒序**（`COALESCE(published_at, created_at) DESC, id DESC`）；置顶不改变后台列表顺序（置顶优先用于公开列表）。列表查询不读取 `content_doc`，正文仅详情接口读取，降低 DB IO 与共享缓存体积。

### 4.2 字段规则

| 字段 | 规则 |
|------|------|
| `title` | 去空白后 1–200 字（字符/rune） |
| `summary` | 去空白后 ≤500 字；公开接口为空时读取期用正文纯文本前 160 字兜底（不落库） |
| `category_id` | 可空=未分类；非空必须是已存在分类 |
| `title_color` | `#RRGGBB`；空/未填归一化为 `#303133`（默认近黑）；保存大写形式 |
| `cover_url` | 空或 `http/https` URL，长度 ≤1024；前端通常先经图片上传接口拿 URL |
| `content`（请求）/ `content_doc`（存储） | 必须为合法 TipTap JSON 文档（见 §5）；接口响应用 `content` 返回 JSON、公开详情用 `content_html` 返回安全 HTML |
| `published_at` | 可空；已发布/隐藏时必须有值；未来时间（`> DB now()`）视为定时显示 |
| `version` | 创建默认 1，每次更新/状态变更递增；`PUT`、分类更新必须提交当前 version，冲突返回 `10203` |

### 4.3 管理端列表视图与过滤

`GET /admin/v1/articles` 查询参数：

- `view`: `all`（默认，全部未删）、`draft`、`published`、`hidden`、`scheduled`（已发布且 `published_at > now()`）、`trash`（仅回收站）。
- `category_id`: 指定分类时包含其所有后代分类的文章；不存在/无文章返回空列表（200）。
- `keyword`: 标题/摘要 `ILIKE` 模糊匹配（转义通配符，不匹配正文）。
- `pinned`: `true`/`false` 过滤置顶状态。
- `sort`: `created_at|published_at|updated_at:asc|desc`；默认文章时间倒序；`published_at` 排序空值置后。
- `page` / `page_size`: 标准分页信封。

### 4.4 管理端接口（16 条，OpenAPI 同源）

| 方法 | 路径 | 权限码 | 说明 |
|------|------|--------|------|
| GET | `/admin/v1/articles` | `admin.content.articles.list` | 文章列表（不含正文） |
| POST | `/admin/v1/articles` | `admin.content.articles.write` | 创建草稿 |
| GET | `/admin/v1/articles/{id}` | `admin.content.articles.list` | 文章详情（含 `content` JSON；回收站不可见） |
| PUT | `/admin/v1/articles/{id}` | `admin.content.articles.write` | 全量更新（`version` 必填） |
| POST | `/admin/v1/articles/{id}/publish` | `admin.content.articles.publish` | 发布/显示 |
| POST | `/admin/v1/articles/{id}/unpublish` | `admin.content.articles.publish` | 下线/隐藏 |
| POST | `/admin/v1/articles/{id}/pin` | `admin.content.articles.write` | 置顶（幂等） |
| POST | `/admin/v1/articles/{id}/unpin` | `admin.content.articles.write` | 取消置顶（幂等） |
| DELETE | `/admin/v1/articles/{id}` | `admin.content.articles.delete` | 移入回收站（软删） |
| POST | `/admin/v1/articles/{id}/restore` | `admin.content.articles.delete` | 从回收站恢复 |
| DELETE | `/admin/v1/articles/{id}/purge` | `admin.content.articles.delete` | 彻底删除（仅回收站） |
| POST | `/admin/v1/article-images` | `admin.content.articles.write` | 上传文章图片（封面/正文共用） |

分类 4 条见 §3；共 6 个权限码（`admin.content.categories.list/write`、`admin.content.articles.list/write/publish/delete`），RBAC API 三元组与菜单随 `12575_rbac_content_seed` 迁移交付。

请求 DTO（snake_case，字段名以 OpenAPI 为准）：

```json
// POST /admin/v1/articles
{
  "title": "示例文章",
  "summary": "摘要",
  "content": { "type": "doc", "content": [] },
  "category_id": "",
  "cover_url": "",
  "title_color": "#303133",
  "published_at": null
}
```

---

## 5. 富文本与图片

### 5.1 富文本安全边界

服务端只接受**TipTap JSON 文档**，不接受裸 HTML；[`domain/richtext.go`](../../internal/modules/content/domain/richtext.go) 在保存时按白名单校验并使用标准库转义渲染安全 HTML：

| 项 | 允许内容 |
|----|---------|
| 根节点 | `type: "doc"`，不含 `attrs/text/marks`；顶层只允许块节点 |
| 块节点 | `paragraph`（`textAlign`）、`heading`（`level` 仅 `2`/`3`，`textAlign`）、`bulletList`、`orderedList`（`start`/`type`）、`blockquote`、`codeBlock`（`language`，仅纯文本子节点）、`horizontalRule`、`image` |
| 行内节点 | `text`、`hardBreak`、`image`；`listItem` 只用于列表内 |
| 文本标记（marks） | `bold`、`italic`、`underline`、`strike`、`link`（`href` 支持 `http/https`、`mailto`、站内 `/...`；固定渲染 `target="_blank" rel="noopener noreferrer"`）、`textStyle`（`color` 为 `#RRGGBB`） |
| 图片属性 | `src`（仅 `http/https` URL，≤1024）、`alt`（≤300）；TipTap 默认的 `title/width/height` 可接受但不输出 |
| 限制 | 文档 ≤256KB、节点 ≤10000、深度 ≤32；未知字段/节点/标记/属性一律拒绝；文本输出全部 HTML 转义 |

公开详情响应包含服务端渲染的 `content_html`；管理端详情返回校验后的 `content` JSON 供编辑器回显。客户端不要直接拼接未转义正文。

### 5.2 图片上传

`POST /admin/v1/article-images`（multipart 字段 `file`）：

- 大小上限 **5MB**（`MaxImageBytes`）；允许 MIME：`image/jpeg`、`image/png`、`image/webp`、`image/gif`；**禁止 SVG**。
- 声明 MIME 与文件头嗅探（`http.DetectContentType`）**双校验**，不一致或类型不支持返回 `21402`（400）。
- 经 `storage.UploadService.Put` 写入对象存储并记录上传台账（`business_type=content_image`），返回 `{ "url": "..." }`；存储不可用返回 `503`。
- 同一接口用于封面图与正文图片；前端编辑器的类型/大小提示与后端白名单一致（[`content/constants.ts`](../../admin/src/views/content/constants.ts)）。

---

## 6. 公开只读 API（client 面）

公开端点无需用户登录（`clientapi` 启用时注册，与 `users.enabled` 无关），受公开读限流策略 `content_public_read`（默认 300 次/分钟/IP）保护：

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/client/v1/article-categories` | 启用分类的公开树（启用祖先剪枝） |
| GET | `/client/v1/articles?category_id=&page=&page_size=` | 公开文章列表（统一分页信封） |
| GET | `/client/v1/articles/{id}` | 公开文章详情（含安全渲染的 `content_html`） |

可见性规则（均以 PostgreSQL 时钟为准）：

- 仅 `deleted_at IS NULL` + `status=1` + `published_at IS NOT NULL` + `published_at <= now()` 的文章可见；**草稿、隐藏、未到定时、回收站**一律不可见，详情统一返回 `404`。
- 公开列表顺序：置顶优先（`is_pinned DESC, pinned_at DESC NULLS LAST`），再按 `published_at DESC, id DESC`；`category_id` 过滤包含其后代分类。
- 公开详情返回 `summary`（空时正文前 160 字兜底）、`content_html`，不返回正文 JSON、作者 ID、操作人、软删字段等管理端内部字段。
- 公开分类节点只含 `id/parent_id/name/sort_order/children`（不暴露状态/版本/操作人）。

```bash
curl -s "http://127.0.0.1:8080/client/v1/articles?page=1&page_size=20"
curl -s "http://127.0.0.1:8080/client/v1/articles/<article-id>"
curl -s "http://127.0.0.1:8080/client/v1/article-categories"
```

---

## 7. 管理端页面

- **文章管理** `/content/articles`：筛选（视图/分类/关键词/排序；API 另支持 `pinned` 过滤）、列表（封面缩略图、标题颜色、置顶标记、发布人、发布日期、状态、更新时间）、新建/编辑抽屉、发布/下线开关、置顶/取消、移入回收站/恢复/彻底删除。列表默认文章时间倒序。
- **分类管理** `/content/categories`：无限层级树表格、状态启停、排序、父级选择、新建/编辑/删除（非空拒绝）。
- **富文本编辑器**（[`RichTextEditor.vue`](../../admin/src/views/content/articles/components/RichTextEditor.vue)）：H2/H3、粗体/斜体/下划线/删除线、文字颜色、对齐、无序/有序列表、引用、代码块、分割线、链接、图片。
- 编辑抽屉默认标题颜色 `#303133`，支持颜色预设/取色、封面上传/移除；图片上传前做类型与 5MB 客户端预检。
- 与消息中心联动：通知/待办带 `ref.type = "content.article"` 时，管理端通知中心跳转 `/content/articles?article_id=<id>` 并直接打开文章编辑抽屉；文章页监听路由 query 变化。

菜单与权限：内容管理目录 `/content`（`module=content`）、文章管理、分类管理；菜单随 `12575_rbac_content_seed` 迁移交付，模块禁用时按 `rbac_menus.module` 过滤。

---

## 8. 多机、缓存与并发

Manifest（[`module.yaml`](../../internal/modules/content/module.yaml)）声明：

```yaml
scaling:
  mode: stateless
state:
  cache:
    entities:
      - name: content.category_tree
        class: shared
        ttl: 60s
        consistency: event
        invalidation: generation
        classification: public
      - name: content.article_list
        class: shared
        ttl: 60s
        consistency: event
        invalidation: generation
        classification: public
      - name: content.article_detail
        class: shared
        ttl: 60s
        negative_ttl: 30s
        consistency: event
        invalidation: generation
        classification: public
```

- 公开读走 **Cache 平面 `shared`（L2 Redis 多机共享）+ DB 真相源**；单机/无缓存存储时直读 DB。TTL 60s；详情负缓存 30s（不存在/不可见详情）。
- 缓存失效采用 **generation**（跨节点 ≤1s 收敛）：分类写操作失效 `content.category_tree` + `content.article_list`；文章写操作失效 `content.article_list` + `content.article_detail`。失效在 DB 写成功后执行。
- 公开可见性/定时发布时间以 **DB 时钟** 判定，避免多节点本地时钟偏差；无定时任务，时间到达后查询自动可见。
- 并发写一致性：分类树变更由 PG advisory lock 串行化；分类/文章更新走 `version` 乐观锁；分类删除由同库事务与外键 `RESTRICT` 双重保护；无跨模块 JOIN/事务/外键。
- 多机部署要求共享同一 PostgreSQL、同一 Redis（`topology=multi`）；对象存储共享；无需 WS/HTTP 粘性。

---

## 9. 错误码与排错

| 码 | HTTP | 触发 |
|----|------|------|
| `21400` | 409 | 分类成环（父级移动到自身/后代） |
| `21401` | 409 | 删除非空分类（`details.children` / `details.articles`） |
| `21402` | 400 | 图片不合规（类型/SVG/超 5MB/MIME 不一致等，`details.reason`） |
| `10203` | 409 | 分类/文章 `version` 乐观锁冲突（重新获取最新数据后重试） |
| `10003` | 404 | 分类/文章不存在（公开面不可见文章同样返回 404） |
| `10004` / `10002` | 409 / 400 | 非法状态转换 / 字段校验失败 |
| `10010` | 503 | 存储或依赖服务不可用（图片上传/发布人资料查询） |

| 现象 | 排查 |
|------|------|
| 内容菜单不出现 / `/admin/v1/articles` 404 | 检查 `content.enabled: true`、`storage.enabled: true`、迁移是否执行、`deployment.profile/modules` 是否包含 `content` |
| 公开接口访问 404 | 检查 `clientapi` 接入面是否启用、`content.enabled`；文章是否已发布且 `published_at <= now()`、未在回收站 |
| 公开列表为空但后台有文章 | 检查文章状态=`已发布`、发布时间是否未来（定时）、分类是否停用（公开树剪枝，但文章列表仍按文章可见性返回） |
| 图片上传 21402 | 客户端 `Content-Type` 与文件头不一致、格式不在 jpeg/png/webp/gif、文件 >5MB 或 SVG |
| 图片上传 503 | `storage.UploadService` 不可用 / 对象存储配置缺失 |
| 更新返回 10203 | 提交的 `version` 已过期，重新读取详情后提交最新 `version` |
| 删除分类 21401 | 先移走/删除子分类与文章（回收站文章也计入） |

---

## 10. 下游扩展约定

- 不要直接读写 `content_categories` / `content_articles`（模块私有表）；下游需要引用文章时只保存 `article_id`，不建跨模块外键/JOIN。
- 可在自己的模块中使用 `ref.type = "content.article"` 关联跳转；客户端跳转路由白名单由前端维护。
- 当前 `content` 未声明跨模块 Go Port/事件；如需在服务端跨模块强依赖内容数据，按基座契约新增 Port 并登记 Manifest/能力后再消费，禁止 import `internal/modules/content/internal` 或复制表结构。
- 内容图片统一走 `storage.UploadService`；存储驱动替换/下游接入见 [下游开发指南 §2.6](downstream-development.md#26-平台服务端口跨模块消费面)。
- 前端接入内容/公开文章示例见 [客户端接入指南 §3.2](client-integration.md#32-端点清单)。

---

适用版本 v2.3.0

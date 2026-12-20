# admin — NetyAdmin 管理端

Vue 3 + Vite + TypeScript + Pinia + Element Plus 的管理端，基于 Geeker-Admin（MIT）定制为 NetyAdmin 基座前端。

## 开发

```bash
pnpm install
pnpm dev          # http://localhost:5173，/admin 与 /client 代理到本机 8080（含 WS）
pnpm type:check   # TS 类型检查
pnpm build:pro    # 生产构建 → admin/dist（后端启动时同源挂载）
```

- 开发期接口走 `.env.development` 的 `VITE_PROXY`（不剥前缀，后端路由自带 `/admin/v1`）；生产 `VITE_API_URL=""` 表示同源。
- 后端需先启动（默认 8080）并完成迁移；账号 `admin`，首启密码由迁移命令输出一次（首次登录需改密，或 `-mode=reset-password` 重置）。

## 功能页

登录、首页、系统管理（管理员/角色/菜单/API/按钮/配置/日志/存储/消息/用户/可观测/邮件设置）、开放平台（应用/API/scope/IP 组）、任务中心、内容管理（文章管理/分类管理/富文本编辑器）、顶栏消息中心（待办/通知/聊天三 tabs、聊天会话/新建会话）。

- 内容管理页面：`src/views/content/articles/`、`src/views/content/categories/`、`src/api/modules/content.ts`；文章编辑抽屉支持 TipTap 富文本（H2/H3、粗斜下划线/删除线、文字颜色、对齐、列表、引用、代码块、分割线、链接、图片）、封面上传、标题颜色（默认 `#303133`）、发布/下线/置顶/回收站；支持路由查询 `?article_id=` 打开编辑抽屉（消息中心通知跳转使用）。
- 消息中心页面：`src/layouts/components/Header/components/Message.vue`、`MessageChat.vue`、`MessageNewChat.vue`；状态在 `src/stores/modules/messageCenter.ts`，API 在 `src/api/modules/message-center.ts`（通知/待办/1:1 聊天、未读汇总、WS 断开重连后 HTTP 补齐）。

## 约定

- `src/api/modules/*`：与后端三面契约对应；`src/constants/status-codes.ts` 由 `scripts/gen/status-codes.mjs` 生成（**禁手改**，改 `contracts/status-codes.yaml` 后重新生成）。
- WS：`src/core/ws/client.ts` 为 admin surface 参考实现（单例连接、ticket 握手、心跳/重连/订阅恢复；终态关闭码停止重连、网络恢复/页面可见唤醒）；频道用 `src/core/ws/channels.ts` 构造（禁手拼）；协议常量与 `internal/modules/realtime/api/protocol`、业务 kind 与 `internal/modules/message/api/ws` 对齐；页面经 `src/hooks/useWebsocket.ts` 消费。
- 消息中心与 WS 业务消息的完整说明见 [docs/guide/ws-message-center.md](../docs/guide/ws-message-center.md)；内容模块说明见 [docs/guide/content-module.md](../docs/guide/content-module.md)。
- 接口契约：`contracts/openapi/admin.v1.yaml`（不要再手写接口文档）。

适用版本 v2.3.0

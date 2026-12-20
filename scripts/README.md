# scripts 台账

脚本目录索引（唯一根目录 `scripts/`，禁止在仓库其他位置散落脚本）。新增/改名脚本必须同步本台账。

| 目录/脚本 | 用途 | 入口 |
|-----------|------|------|
| `scripts/ci/run.mjs` | 全量门禁聚合（gofmt/build/vet/契约生成物/架构/前端质量/Bundle 预算） | `node scripts/ci/run.mjs` |
| `scripts/ci/check-*.mjs` | 单项静态门禁（状态码/迁移/RBAC 权限码/TS 字面量/Profile 矩阵/Manifest/Bundle 预算/Namespace/OpenAPI 破坏性 diff 与 swag 重生成一致性/import 图/staticcheck/eslint/vue-tsc/Redis key/字面量/contracts 镜像/cache 准入/依赖预算/spec 同步/事件目录） | 由 `run.mjs` 调度 |
| `scripts/gen/status-codes.mjs` | 契约生成器：`contracts/status-codes.yaml` → Go/TS 常量 + 状态码索引 | `node scripts/gen/status-codes.mjs [--check]` |
| `scripts/gen/capabilities.mjs` | 契约生成器：`contracts/capabilities.yaml` + `profiles.yaml` → `internal/kernel/capability/catalog_gen.go` | `node scripts/gen/capabilities.mjs [--check]` |
| `scripts/gen/split-openapi.mjs` | 将 swag 生成物拆分为 admin/client/gateway OpenAPI 契约 | `node scripts/gen/split-openapi.mjs <swagger.yaml>` |
| `scripts/rules/` | 规则门禁 Hook（SessionStart ACK / PreToolUse 拦截 / Stop 校验） | 由 ZCode Hook 自动调用；人工 `node scripts/rules/ack.mjs <hash>` |
| `scripts/scaffold/new-module.mjs` | 新模块脚手架（Manifest + 标准分层骨架 + keys 快照） | `node scripts/scaffold/new-module.mjs <name>` |
| `scripts/build-release.mjs` | 本地发布构建（交叉编译 + 前端产物包） | `node scripts/build-release.mjs` |
| `scripts/make-release-repo.mjs` | 生成对外成品树（排除测试/CI/内部文档；见发布纪律） | `node scripts/make-release-repo.mjs <out-dir> [--force]` |

> 已移除：`scripts/bench/*`（历史基准脚本已清理；压测按 `docs/rules/slo.md` §4 本机手工执行）。

-- +goose Up
-- 权限种子路径/缺行对偶修复（check-rbac-perms 路由三元组门禁）：
-- audit 操作日志实际路由 /admin/v1/operation-logs；补齐 config 删除/历史、
-- gw 应用状态/可用 scope/网关 API 白名单、menus 批删、roles grants、
-- admins roles 绑定、users 详情行。历史迁移不可改（checksum 纪律），以本迁移
-- upsert 修正/补行。
INSERT INTO rbac_apis (id, method, path, act, summary) VALUES
    ('rbac-api-audit-list', 'GET', '/admin/v1/operation-logs', 'admin.logs.list', '审计列表'),
    ('rbac-api-audit-get', 'GET', '/admin/v1/operation-logs/:id', 'admin.logs.get', '审计详情'),
    ('rbac-api-audit-export', 'GET', '/admin/v1/operation-logs/export', 'admin.logs.export', '审计导出'),
    ('rbac-api-cc-config-delete', 'DELETE', '/admin/v1/configs/:group/:key', 'admin.configs.update', '删除配置键'),
    ('rbac-api-cc-config-history', 'GET', '/admin/v1/configs/history', 'admin.configs.list', '配置历史'),
    ('rbac-api-gw-apps-status', 'PUT', '/admin/v1/open/apps/:id/status', 'admin.gw.apps.update', '应用启停'),
    ('rbac-api-gw-apps-available-scopes', 'GET', '/admin/v1/open/apps/available-scopes', 'admin.gw.apps.list', '应用可用 scope 列表'),
    ('rbac-api-gw-apis-scope-apis', 'GET', '/admin/v1/open/apis/scope-apis', 'admin.gw.apis.list', 'scope 白名单查询'),
    ('rbac-api-rb-menus-batch-delete', 'POST', '/admin/v1/menus/batch-delete', 'admin.menus.delete', '批量删除菜单'),
    ('rbac-api-rb-roles-grants', 'GET', '/admin/v1/roles/:id/grants', 'admin.roles.get', '角色授权回显'),
    ('rbac-api-rb-admin-roles-get', 'GET', '/admin/v1/admins/:id/roles', 'admin.roles.get', '管理员角色查询'),
    ('rbac-api-rb-admin-roles-put', 'PUT', '/admin/v1/admins/:id/roles', 'admin.roles.bind', '管理员角色分配'),
    ('rbac-api-users-get', 'GET', '/admin/v1/users/:id', 'admin.users.list', '用户详情')
ON CONFLICT (id) DO UPDATE SET
    method = EXCLUDED.method,
    path = EXCLUDED.path,
    act = EXCLUDED.act,
    summary = EXCLUDED.summary,
    updated_at = now();

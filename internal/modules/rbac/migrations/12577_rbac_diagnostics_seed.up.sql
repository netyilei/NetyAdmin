-- +goose Up
-- 诊断面权限种子（权限码与 cmd/netyadmin/diagnostics_routes.go 常量同名——
-- check-rbac-perms 三元组对偶：GET /admin/v1/system/diagnostics 与 /:name）。
INSERT INTO rbac_apis (id, method, path, act, summary) VALUES
    ('rbac-api-diag-list', 'GET', '/admin/v1/system/diagnostics', 'admin.system.diagnostics', '诊断分类清单'),
    ('rbac-api-diag-detail', 'GET', '/admin/v1/system/diagnostics/:name', 'admin.system.diagnostics', '诊断面快照')
ON CONFLICT (id) DO NOTHING;
-- +goose Down
DELETE FROM rbac_apis WHERE id IN (
    'rbac-api-diag-list',
    'rbac-api-diag-detail'
);

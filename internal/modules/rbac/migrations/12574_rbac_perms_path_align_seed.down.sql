-- +goose Down
UPDATE rbac_apis SET path = '/admin/v1/logs' WHERE id = 'rbac-api-audit-list';
UPDATE rbac_apis SET path = '/admin/v1/logs/:id' WHERE id = 'rbac-api-audit-get';
UPDATE rbac_apis SET path = '/admin/v1/logs/export' WHERE id = 'rbac-api-audit-export';
DELETE FROM rbac_apis WHERE id IN (
    'rbac-api-cc-config-delete', 'rbac-api-cc-config-history',
    'rbac-api-gw-apps-status', 'rbac-api-gw-apps-available-scopes', 'rbac-api-gw-apis-scope-apis',
    'rbac-api-rb-menus-batch-delete', 'rbac-api-rb-roles-grants',
    'rbac-api-rb-admin-roles-get', 'rbac-api-rb-admin-roles-put',
    'rbac-api-users-get');

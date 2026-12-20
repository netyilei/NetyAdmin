-- +goose Down
DELETE FROM rbac_apis WHERE id IN (
    'rbac-api-diag-list',
    'rbac-api-diag-detail'
);

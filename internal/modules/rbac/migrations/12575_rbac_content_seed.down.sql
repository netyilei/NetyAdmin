-- +goose Down
DELETE FROM rbac_menus WHERE id IN ('rbac-menu-content', 'rbac-menu-content-articles', 'rbac-menu-content-categories');
DELETE FROM rbac_apis WHERE id IN (
    'rbac-api-content-categories-list', 'rbac-api-content-categories-create',
    'rbac-api-content-categories-update', 'rbac-api-content-categories-delete',
    'rbac-api-content-articles-list', 'rbac-api-content-articles-create',
    'rbac-api-content-articles-get', 'rbac-api-content-articles-update',
    'rbac-api-content-articles-publish', 'rbac-api-content-articles-unpublish',
    'rbac-api-content-articles-pin', 'rbac-api-content-articles-unpin',
    'rbac-api-content-articles-delete', 'rbac-api-content-articles-restore',
    'rbac-api-content-articles-purge', 'rbac-api-content-article-images-upload');

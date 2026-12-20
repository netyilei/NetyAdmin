-- +goose Up
-- 内容模块（content）权限与菜单种子：权限码与 internal/modules/content/api/keys 同源；
-- 路由三元组与 adapters/adminapi.go 对偶（check-rbac-perms 强制）。
INSERT INTO rbac_apis (id, method, path, act, summary) VALUES
    ('rbac-api-content-categories-list', 'GET', '/admin/v1/article-categories', 'admin.content.categories.list', '分类树'),
    ('rbac-api-content-categories-create', 'POST', '/admin/v1/article-categories', 'admin.content.categories.write', '创建分类'),
    ('rbac-api-content-categories-update', 'PUT', '/admin/v1/article-categories/:id', 'admin.content.categories.write', '更新分类'),
    ('rbac-api-content-categories-delete', 'DELETE', '/admin/v1/article-categories/:id', 'admin.content.categories.write', '删除分类'),
    ('rbac-api-content-articles-list', 'GET', '/admin/v1/articles', 'admin.content.articles.list', '文章列表'),
    ('rbac-api-content-articles-create', 'POST', '/admin/v1/articles', 'admin.content.articles.write', '创建文章'),
    ('rbac-api-content-articles-get', 'GET', '/admin/v1/articles/:id', 'admin.content.articles.list', '文章详情'),
    ('rbac-api-content-articles-update', 'PUT', '/admin/v1/articles/:id', 'admin.content.articles.write', '更新文章'),
    ('rbac-api-content-articles-publish', 'POST', '/admin/v1/articles/:id/publish', 'admin.content.articles.publish', '发布文章'),
    ('rbac-api-content-articles-unpublish', 'POST', '/admin/v1/articles/:id/unpublish', 'admin.content.articles.publish', '下线文章'),
    ('rbac-api-content-articles-pin', 'POST', '/admin/v1/articles/:id/pin', 'admin.content.articles.write', '置顶文章'),
    ('rbac-api-content-articles-unpin', 'POST', '/admin/v1/articles/:id/unpin', 'admin.content.articles.write', '取消置顶'),
    ('rbac-api-content-articles-delete', 'DELETE', '/admin/v1/articles/:id', 'admin.content.articles.delete', '移入回收站'),
    ('rbac-api-content-articles-restore', 'POST', '/admin/v1/articles/:id/restore', 'admin.content.articles.delete', '恢复回收站文章'),
    ('rbac-api-content-articles-purge', 'DELETE', '/admin/v1/articles/:id/purge', 'admin.content.articles.delete', '彻底删除文章'),
    ('rbac-api-content-article-images-upload', 'POST', '/admin/v1/article-images', 'admin.content.articles.write', '上传文章图片')
ON CONFLICT (id) DO NOTHING;

INSERT INTO rbac_menus (id, parent_id, name, path, component, icon, sort_order, hidden, status, module) VALUES
    ('rbac-menu-content', '', '内容管理', '/content', '', 'Document', 15, false, 1, 'content'),
    ('rbac-menu-content-articles', 'rbac-menu-content', '文章管理', '/content/articles', '/content/articles/index', 'Document', 16, false, 1, 'content'),
    ('rbac-menu-content-categories', 'rbac-menu-content', '分类管理', '/content/categories', '/content/categories/index', 'FolderOpened', 17, false, 1, 'content')
ON CONFLICT (id) DO NOTHING;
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

-- +goose Up
-- 列表索引：后台默认文章时间倒序 / 分类筛选 / 客户端置顶+发布时间倒序（外键见 12403 constraints）。
CREATE INDEX idx_content_articles_admin_date
    ON content_articles ((COALESCE(published_at, created_at)) DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX idx_content_articles_category_date
    ON content_articles (category_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;
CREATE INDEX idx_content_articles_client_list
    ON content_articles (is_pinned DESC, pinned_at DESC NULLS LAST, published_at DESC, id DESC)
    WHERE status = 1 AND deleted_at IS NULL;
-- 分类删除守卫计数（含回收站/隐藏——不带 deleted_at 过滤；审计 #41）
CREATE INDEX idx_content_articles_category_all ON content_articles (category_id);

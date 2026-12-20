-- +goose Up
-- 文章所属分类外键：分类下有文章时 RESTRICT 删除。
ALTER TABLE content_articles
    ADD CONSTRAINT fk_content_articles_category FOREIGN KEY (category_id)
    REFERENCES content_categories (id) ON DELETE RESTRICT;

-- +goose Up
-- 自关联外键：子分类存在时 RESTRICT 删除。
ALTER TABLE content_categories
    ADD CONSTRAINT fk_content_categories_parent FOREIGN KEY (parent_id)
    REFERENCES content_categories (id) ON DELETE RESTRICT;

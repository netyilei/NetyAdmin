-- +goose Up
-- 分类树同级排序索引（外键约束见 12402 constraints）。
CREATE INDEX idx_content_categories_parent_sort ON content_categories (parent_id, sort_order, id);

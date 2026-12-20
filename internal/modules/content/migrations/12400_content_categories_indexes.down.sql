-- +goose Down
DROP INDEX IF EXISTS idx_content_categories_parent_sort;

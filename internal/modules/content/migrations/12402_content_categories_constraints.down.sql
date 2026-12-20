-- +goose Down
ALTER TABLE content_categories DROP CONSTRAINT IF EXISTS fk_content_categories_parent;

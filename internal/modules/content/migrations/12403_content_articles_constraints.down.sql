-- +goose Down
ALTER TABLE content_articles DROP CONSTRAINT IF EXISTS fk_content_articles_category;

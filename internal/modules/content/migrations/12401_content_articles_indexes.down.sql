-- +goose Down
DROP INDEX IF EXISTS idx_content_articles_category_all;
DROP INDEX IF EXISTS idx_content_articles_client_list;
DROP INDEX IF EXISTS idx_content_articles_category_date;
DROP INDEX IF EXISTS idx_content_articles_admin_date;

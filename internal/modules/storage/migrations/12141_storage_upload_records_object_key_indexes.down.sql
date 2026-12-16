-- +goose Down
DROP INDEX IF EXISTS idx_storage_records_object_key;

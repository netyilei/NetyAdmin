-- +goose Down
DROP INDEX IF EXISTS uk_users_phone_bidx;
DROP INDEX IF EXISTS idx_users_status_created;

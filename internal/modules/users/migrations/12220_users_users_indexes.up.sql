-- +goose Up
-- 手机号唯一约束建在盲索引上（密文列不可等值/唯一；空串=无手机号不约束）。
CREATE UNIQUE INDEX uk_users_phone_bidx ON users (phone_bidx) WHERE phone_bidx <> '';
CREATE INDEX idx_users_status_created ON users (status, created_at DESC);
-- +goose Down
DROP INDEX IF EXISTS idx_users_status_created;
DROP INDEX IF EXISTS uk_users_phone_bidx;

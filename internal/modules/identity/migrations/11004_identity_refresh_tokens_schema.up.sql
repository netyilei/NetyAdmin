-- +goose Up
-- admin_refresh_tokens：single 无 Redis 启动期 DB 会话后端的 refresh 绑定与一次性轮换
-- 存储（token 只存 sha256 摘要，不落明文）；session_id 外键随 admin_sessions 删除级联。
CREATE TABLE admin_refresh_tokens (
    token_hash text PRIMARY KEY,
    session_id text NOT NULL REFERENCES admin_sessions(session_id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX idx_admin_refresh_tokens_session ON admin_refresh_tokens (session_id);
CREATE INDEX idx_admin_refresh_tokens_expires ON admin_refresh_tokens (expires_at);

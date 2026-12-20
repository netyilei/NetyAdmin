-- +goose Up
CREATE UNIQUE INDEX uk_message_todos_assignee_dedupe
    ON message_todos (assignee_type, assignee_id, dedupe_key)
    WHERE dedupe_key IS NOT NULL;
CREATE INDEX idx_message_todos_assignee_status
    ON message_todos (assignee_type, assignee_id, status, created_at DESC, id DESC);
CREATE INDEX idx_message_todos_assignee_open
    ON message_todos (assignee_type, assignee_id)
    WHERE status = 1;
-- +goose Down
DROP INDEX IF EXISTS idx_message_todos_assignee_open;
DROP INDEX IF EXISTS idx_message_todos_assignee_status;
DROP INDEX IF EXISTS uk_message_todos_assignee_dedupe;

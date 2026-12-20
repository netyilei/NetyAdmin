-- +goose Down
DROP INDEX IF EXISTS idx_message_todos_assignee_open;
DROP INDEX IF EXISTS idx_message_todos_assignee_status;
DROP INDEX IF EXISTS uk_message_todos_assignee_dedupe;

-- +goose Down
DROP INDEX IF EXISTS idx_message_notices_recipient_unread;
DROP INDEX IF EXISTS idx_message_notices_recipient_created;
DROP INDEX IF EXISTS uk_message_notices_recipient_dedupe;

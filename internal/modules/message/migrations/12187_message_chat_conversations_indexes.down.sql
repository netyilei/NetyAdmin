-- +goose Down
DROP INDEX IF EXISTS idx_message_chat_conversations_last_message;
DROP INDEX IF EXISTS uk_message_chat_conversations_direct_key;

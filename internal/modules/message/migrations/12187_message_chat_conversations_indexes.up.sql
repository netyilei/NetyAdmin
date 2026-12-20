-- +goose Up
CREATE UNIQUE INDEX uk_message_chat_conversations_direct_key
    ON message_chat_conversations (direct_key);
CREATE INDEX idx_message_chat_conversations_last_message
    ON message_chat_conversations (last_message_at DESC, id DESC);
-- +goose Down
DROP INDEX IF EXISTS idx_message_chat_conversations_last_message;
DROP INDEX IF EXISTS uk_message_chat_conversations_direct_key;

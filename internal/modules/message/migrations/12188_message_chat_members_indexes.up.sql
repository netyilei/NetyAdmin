-- +goose Up
CREATE UNIQUE INDEX uk_message_chat_members_member
    ON message_chat_members (conversation_id, member_type, member_id);
CREATE INDEX idx_message_chat_members_lookup
    ON message_chat_members (member_type, member_id, conversation_id);
-- +goose Down
DROP INDEX IF EXISTS idx_message_chat_members_lookup;

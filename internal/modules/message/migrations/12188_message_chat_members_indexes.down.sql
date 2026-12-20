-- +goose Down
DROP INDEX IF EXISTS idx_message_chat_members_lookup;
DROP INDEX IF EXISTS uk_message_chat_members_member;

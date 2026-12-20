-- +goose Up
CREATE UNIQUE INDEX uk_message_chat_messages_conversation_seq
    ON message_chat_messages (conversation_id, seq);
CREATE UNIQUE INDEX uk_message_chat_messages_client_msg
    ON message_chat_messages (conversation_id, sender_type, sender_id, client_msg_id);
-- +goose Down
DROP INDEX IF EXISTS uk_message_chat_messages_client_msg;
DROP INDEX IF EXISTS uk_message_chat_messages_conversation_seq;

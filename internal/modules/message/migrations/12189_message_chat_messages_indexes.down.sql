-- +goose Down
DROP INDEX IF EXISTS uk_message_chat_messages_client_msg;
DROP INDEX IF EXISTS uk_message_chat_messages_conversation_seq;

-- +goose Up
-- message_chat_messages：会话消息（会话内 seq 单调递增；client_msg_id 幂等）。
CREATE TABLE message_chat_messages (
    id              text PRIMARY KEY,
    conversation_id text NOT NULL,
    seq             bigint NOT NULL,
    sender_type     smallint NOT NULL,
    sender_id       text NOT NULL,
    client_msg_id   text NOT NULL,
    content_type    smallint NOT NULL DEFAULT 1,
    body            text NOT NULL,
    created_by      text NOT NULL DEFAULT '',
    updated_by      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

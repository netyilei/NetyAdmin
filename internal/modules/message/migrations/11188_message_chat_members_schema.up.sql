-- +goose Up
-- message_chat_members：会话成员与已读游标（只存在于 message 模块内）。
CREATE TABLE message_chat_members (
    id              text PRIMARY KEY,
    conversation_id text NOT NULL,
    member_type     smallint NOT NULL,
    member_id       text NOT NULL,
    last_read_seq   bigint NOT NULL DEFAULT 0,
    joined_at       timestamptz NOT NULL DEFAULT now(),
    created_by      text NOT NULL DEFAULT '',
    updated_by      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

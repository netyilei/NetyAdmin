-- +goose Up
-- message_chat_conversations：1:1 会话（kind=1 direct；direct_key 唯一防重复会话）。
CREATE TABLE message_chat_conversations (
    id              text PRIMARY KEY,
    kind            smallint NOT NULL DEFAULT 1,
    direct_key      text NOT NULL,
    last_seq        bigint NOT NULL DEFAULT 0,
    last_message_at timestamptz,
    created_by_type smallint NOT NULL DEFAULT 0,
    created_by_id   text NOT NULL DEFAULT '',
    created_by      text NOT NULL DEFAULT '',
    updated_by      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

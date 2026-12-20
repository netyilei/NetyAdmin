-- +goose Up
-- message_todos：待办（状态 1=open/2=done/3=cancelled；version 乐观锁）。
CREATE TABLE message_todos (
    id            text PRIMARY KEY,
    assignee_type smallint NOT NULL,
    assignee_id   text NOT NULL,
    title         text NOT NULL,
    description   text NOT NULL DEFAULT '',
    status        smallint NOT NULL DEFAULT 1,
    priority      smallint NOT NULL DEFAULT 2,
    due_at        timestamptz,
    ref_type      text NOT NULL DEFAULT '',
    ref_id        text NOT NULL DEFAULT '',
    source_module text NOT NULL DEFAULT '',
    source_id     text NOT NULL DEFAULT '',
    dedupe_key    text,
    version       integer NOT NULL DEFAULT 1,
    completed_at  timestamptz,
    created_by    text NOT NULL DEFAULT '',
    updated_by    text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

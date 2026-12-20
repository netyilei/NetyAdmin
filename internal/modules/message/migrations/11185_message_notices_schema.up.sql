-- +goose Up
-- message_notices：通知收件记录（recipient_type 1=admin / 2=user；幂等 dedupe_key 可空）。
CREATE TABLE message_notices (
    id             text PRIMARY KEY,
    recipient_type smallint NOT NULL,
    recipient_id   text NOT NULL,
    title          text NOT NULL,
    summary        text NOT NULL DEFAULT '',
    level          smallint NOT NULL DEFAULT 1,
    ref_type       text NOT NULL DEFAULT '',
    ref_id         text NOT NULL DEFAULT '',
    source_module  text NOT NULL DEFAULT '',
    source_id      text NOT NULL DEFAULT '',
    dedupe_key     text,
    read_at        timestamptz,
    created_by     text NOT NULL DEFAULT '',
    updated_by     text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

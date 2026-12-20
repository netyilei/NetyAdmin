-- +goose Up
CREATE UNIQUE INDEX uk_message_notices_recipient_dedupe
    ON message_notices (recipient_type, recipient_id, dedupe_key)
    WHERE dedupe_key IS NOT NULL;
CREATE INDEX idx_message_notices_recipient_created
    ON message_notices (recipient_type, recipient_id, created_at DESC, id DESC);
CREATE INDEX idx_message_notices_recipient_unread
    ON message_notices (recipient_type, recipient_id)
    WHERE read_at IS NULL;

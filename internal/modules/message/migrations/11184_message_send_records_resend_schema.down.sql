-- +goose Down
ALTER TABLE message_send_records DROP COLUMN IF EXISTS resend_of;

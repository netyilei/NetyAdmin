-- +goose Down
DROP INDEX IF EXISTS uk_message_records_resend_inflight;

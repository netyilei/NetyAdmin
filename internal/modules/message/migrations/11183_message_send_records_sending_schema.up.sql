-- +goose Up
-- sending 态租约时间戳（worker/RetryJob 发送中判定 + 崩溃租约过期回收；
-- status=4 sending 由 Claim CAS 置位）。
ALTER TABLE message_send_records ADD COLUMN sending_at timestamptz;

-- +goose Down
-- 先回落 sending 租约行（旧模型无 status=4，否则重试/扫描永久忽略该行）。
UPDATE message_send_records SET status = 1 WHERE status = 4;
ALTER TABLE message_send_records DROP COLUMN IF EXISTS sending_at;

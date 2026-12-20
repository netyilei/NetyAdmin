-- +goose Up
-- 同一原记录仅允许一条在途重发（pending/sending 或 failed 且 retries < MaxRetries）；
-- 重发记录转终态后索引释放，允许后续串行重发。predicate retries<3 与
-- domain.MaxRetries 同口径（发布后改动需新迁移重建索引）。
CREATE UNIQUE INDEX uk_message_records_resend_inflight
    ON message_send_records (resend_of)
    WHERE resend_of IS NOT NULL
      AND (status IN (1, 4) OR (status = 3 AND retries < 3));

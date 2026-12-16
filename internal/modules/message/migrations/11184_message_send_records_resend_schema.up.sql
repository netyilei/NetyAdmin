-- +goose Up
-- 重发来源列（resend_of）：记录重发链来源，配合部分唯一索引阻塞同一原记录的
-- 并发/在途重复重发（旧记录仍为终态，业务语义为可串行重发）。
ALTER TABLE message_send_records ADD COLUMN resend_of text;
-- +goose Down
ALTER TABLE message_send_records DROP COLUMN IF EXISTS resend_of;

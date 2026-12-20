-- +goose Up
-- 查询清单：列表（type+created_at）、actor 溯源（actor+created_at）、retention 清理（created_at）、
-- request_id 关联查询、action 时间线（审计 #41）。
CREATE INDEX idx_operation_logs_type_created ON operation_logs (type, created_at);
CREATE INDEX idx_operation_logs_actor_created ON operation_logs (actor_id, created_at);
CREATE INDEX idx_operation_logs_created_at ON operation_logs (created_at);
CREATE INDEX idx_operation_logs_request_id ON operation_logs (request_id);
CREATE INDEX idx_operation_logs_action_created ON operation_logs (action, created_at);

-- +goose Down
DROP INDEX IF EXISTS idx_operation_logs_action_created;
DROP INDEX IF EXISTS idx_operation_logs_request_id;
DROP INDEX IF EXISTS idx_operation_logs_type_created;
DROP INDEX IF EXISTS idx_operation_logs_actor_created;
DROP INDEX IF EXISTS idx_operation_logs_created_at;

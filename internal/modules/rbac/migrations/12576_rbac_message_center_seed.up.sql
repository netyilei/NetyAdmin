-- +goose Up
-- 消息中心 admin API 权限种子（权限码与 modules/message/api/keys 同源；
-- 路由三元组与 adapters/adminapi_center.go 对偶）。
INSERT INTO rbac_apis (id, method, path, act, summary) VALUES
    ('rbac-api-msg-center-summary', 'GET', '/admin/v1/message/center/summary', 'admin.message.center.summary', '消息中心汇总'),
    ('rbac-api-msg-notices-list', 'GET', '/admin/v1/message/notices', 'admin.message.notice.list', '通知列表'),
    ('rbac-api-msg-notices-read', 'POST', '/admin/v1/message/notices/:id/read', 'admin.message.notice.read', '通知已读'),
    ('rbac-api-msg-notices-read-all', 'POST', '/admin/v1/message/notices/read-all', 'admin.message.notice.read', '通知全部已读'),
    ('rbac-api-msg-todos-list', 'GET', '/admin/v1/message/todos', 'admin.message.todo.list', '待办列表'),
    ('rbac-api-msg-todos-complete', 'POST', '/admin/v1/message/todos/:id/complete', 'admin.message.todo.write', '完成待办'),
    ('rbac-api-msg-todos-cancel', 'POST', '/admin/v1/message/todos/:id/cancel', 'admin.message.todo.write', '取消待办'),
    ('rbac-api-msg-chat-convs-list', 'GET', '/admin/v1/message/chat/conversations', 'admin.message.chat.list', '聊天会话列表'),
    ('rbac-api-msg-chat-convs-ensure', 'POST', '/admin/v1/message/chat/conversations', 'admin.message.chat.write', '创建/确保聊天会话'),
    ('rbac-api-msg-chat-msgs-list', 'GET', '/admin/v1/message/chat/conversations/:id/messages', 'admin.message.chat.list', '聊天消息列表'),
    ('rbac-api-msg-chat-msgs-send', 'POST', '/admin/v1/message/chat/conversations/:id/messages', 'admin.message.chat.write', '发送聊天消息'),
    ('rbac-api-msg-chat-read', 'POST', '/admin/v1/message/chat/conversations/:id/read', 'admin.message.chat.write', '推进聊天已读')
ON CONFLICT (id) DO NOTHING;
-- +goose Down
DELETE FROM rbac_apis WHERE id IN (
    'rbac-api-msg-center-summary',
    'rbac-api-msg-notices-list', 'rbac-api-msg-notices-read', 'rbac-api-msg-notices-read-all',
    'rbac-api-msg-todos-list', 'rbac-api-msg-todos-complete', 'rbac-api-msg-todos-cancel',
    'rbac-api-msg-chat-convs-list', 'rbac-api-msg-chat-convs-ensure',
    'rbac-api-msg-chat-msgs-list', 'rbac-api-msg-chat-msgs-send', 'rbac-api-msg-chat-read');

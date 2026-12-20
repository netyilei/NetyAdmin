-- +goose Down
DELETE FROM rbac_apis WHERE id IN (
    'rbac-api-msg-center-summary',
    'rbac-api-msg-notices-list', 'rbac-api-msg-notices-read', 'rbac-api-msg-notices-read-all',
    'rbac-api-msg-todos-list', 'rbac-api-msg-todos-complete', 'rbac-api-msg-todos-cancel',
    'rbac-api-msg-chat-convs-list', 'rbac-api-msg-chat-convs-ensure',
    'rbac-api-msg-chat-msgs-list', 'rbac-api-msg-chat-msgs-send', 'rbac-api-msg-chat-read');

// Package keys 是 message 的权限码/key 唯一封装。
package keys

// 管理面权限码（act 与 rbac_apis 种子同源——12560）。
const (
	PermTemplatesList  = "admin.message.templates.list"
	PermTemplatesWrite = "admin.message.templates.write"
	PermRecordsList    = "admin.message.records.list"
	PermSend           = "admin.message.send"
)

// 站内信。
const PermInboxSend = "admin.message.inbox.send"

// 消息中心（通知/待办/聊天；与 rbac_apis 种子 12576 逐条对偶）。
const (
	PermCenterSummary = "admin.message.center.summary"
	PermNoticeList    = "admin.message.notice.list"
	PermNoticeRead    = "admin.message.notice.read"
	PermTodoList      = "admin.message.todo.list"
	PermTodoWrite     = "admin.message.todo.write"
	PermChatList      = "admin.message.chat.list"
	PermChatWrite     = "admin.message.chat.write"
)

// Package ws 是消息中心内置业务消息 kind/data 的唯一封装（ws-protocol §3.1；
// 通用信封/Publisher 在 realtime/api）。字段名是前端/下游契约；禁止在业务代码手写字符串。
package ws

import "time"

const (
	KindNoticeCreated      = "message.notice.created"
	KindTodoCreated        = "message.todo.created"
	KindTodoUpdated        = "message.todo.updated"
	KindChatMessageCreated = "message.chat.message.created"
)

// NoticeData 是 message.notice.created 的 data。
type NoticeData struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Level   string `json:"level"`
}

// TodoData 是 message.todo.created / message.todo.updated 的 data。
type TodoData struct {
	Title    string     `json:"title"`
	Status   string     `json:"status"`
	Priority string     `json:"priority"`
	DueAt    *time.Time `json:"due_at"`
	Version  int        `json:"version"`
}

// ChatSender 是聊天消息发送者。
type ChatSender struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// ChatMessageData 是 message.chat.message.created 的 data。
type ChatMessageData struct {
	ConversationID string     `json:"conversation_id"`
	Seq            int64      `json:"seq"`
	Sender         ChatSender `json:"sender"`
	ContentType    string     `json:"content_type"`
	Body           string     `json:"body"`
	ClientMsgID    string     `json:"client_msg_id"`
	CreatedAt      time.Time  `json:"created_at"`
}

// center.go：消息中心跨模块/HTTP 端口契约（通知/待办/聊天）。
// 只暴露中性 DTO 与接口；禁止透传 application/domain 类型。
package api

import (
	"context"
	"errors"
	"time"
)

// Ref 是内部跳转/关联目标（type+id；禁止任意 URL）。
type Ref struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
}

// Recipient 是通知收件人（type=admin|user）。
type Recipient struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// NoticeInput 是通知创建输入。
type NoticeInput struct {
	Title        string
	Summary      string
	Level        string // info|warning|urgent（空=info）
	Ref          *Ref
	Recipients   []Recipient
	SourceModule string
	SourceID     string
	DedupeKey    string // 必填：幂等键（同收件人/负责人下唯一；重复返回原 ID 不重推）
	CreatedBy    string
}

// Notice 是通知创建端口（注册名 message.Notice）——幂等（dedupe key 冲突复用原记录）。
type Notice interface {
	Create(ctx context.Context, in NoticeInput) (ids []string, err error)
}

// TodoInput 是待办创建输入。
type TodoInput struct {
	AssigneeType string // admin|user
	AssigneeID   string
	Title        string
	Description  string
	Priority     string // low|normal|high（空=normal）
	DueAt        *time.Time
	Ref          *Ref
	SourceModule string
	SourceID     string
	DedupeKey    string // 必填：幂等键（同收件人/负责人下唯一；重复返回原 ID 不重推）
	CreatedBy    string
}

// Todo 是待办端口（注册名 message.Todo）。
type Todo interface {
	Create(ctx context.Context, in TodoInput) (id string, err error)
	Complete(ctx context.Context, id string) error
	Cancel(ctx context.Context, id string) error
}

// EnsureDirectInput 确保 1:1 会话（管理员↔管理员 / 管理员↔用户；禁止 user↔user）。
type EnsureDirectInput struct {
	ActorType string // admin|user
	ActorID   string
	PeerType  string // admin|user
	PeerID    string
}

// SendMessageInput 是聊天消息发送输入（client_msg_id 幂等）。
type SendMessageInput struct {
	ConversationID string
	SenderType     string // admin|user
	SenderID       string
	ClientMsgID    string
	ContentType    string // 首版 text
	Body           string
}

// ChatMessage 是聊天消息投影。
type ChatMessage struct {
	ID             string
	ConversationID string
	Seq            int64
	SenderType     string
	SenderID       string
	ClientMsgID    string
	ContentType    string
	Body           string
	CreatedAt      time.Time
}

// Chat 是聊天端口（注册名 message.Chat）。
type Chat interface {
	EnsureDirect(ctx context.Context, in EnsureDirectInput) (conversationID string, err error)
	SendMessage(ctx context.Context, in SendMessageInput) (ChatMessage, error)
}

// PrincipalProfile 是跨模块只读主体资料（聊天成员展示；PII 按调用面策略）。
type PrincipalProfile struct {
	Type      string
	ID        string
	Username  string
	Name      string
	AvatarURL string
	Disabled  bool // 账号已禁用（禁用主体不得建会话——EnsureDirect 拒绝）
}

// PrincipalDirectory 是管理员/用户资料只读查询（组合根注入；禁止跨模块 JOIN）。
type PrincipalDirectory interface {
	Lookup(ctx context.Context, principalType, id string) (PrincipalProfile, error)
	// LookupMany 批量查询（key=ID；不存在者缺席——列表展示面单次批量取，
	// 消除逐会话 N+1）。
	LookupMany(ctx context.Context, principalType string, ids []string) (map[string]PrincipalProfile, error)
}

// 端口/中心错误哨兵（调用方用 errors.Is 判定；细节文本仅排障）。
var (
	ErrInvalidInput         = errors.New("message: invalid input")
	ErrNoticeNotFound       = errors.New("message: notice not found")
	ErrTodoNotFound         = errors.New("message: todo not found")
	ErrTodoStatusConflict   = errors.New("message: todo status conflict")
	ErrChatInvalid          = errors.New("message: chat invalid")
	ErrChatSelf             = errors.New("message: chat self conversation is not allowed")
	ErrConversationNotFound = errors.New("message: chat conversation not found")
	ErrPrincipalNotFound    = errors.New("message: principal not found")
	ErrDirectoryUnavailable = errors.New("message: principal directory unavailable")
)

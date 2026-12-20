// center.go：消息中心领域模型（通知/待办/1:1 聊天）。
// 枚举落库 smallint；API/WS 边界使用稳定字符串名（admin/user、open/done/cancelled 等）。
package domain

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	RecipientAdmin int16 = 1
	RecipientUser  int16 = 2
)

// API/WS 边界稳定字符串名（禁裸字面量）。
const (
	PrincipalAdmin  = "admin"
	PrincipalUser   = "user"
	ContentTypeText = "text"
)

const (
	LevelInfo    int16 = 1
	LevelWarning int16 = 2
	LevelUrgent  int16 = 3
)

const (
	TodoStatusOpen      int16 = 1
	TodoStatusDone      int16 = 2
	TodoStatusCancelled int16 = 3
)

const (
	TodoPriorityLow    int16 = 1
	TodoPriorityNormal int16 = 2
	TodoPriorityHigh   int16 = 3
)

const (
	ChatKindDirect    int16 = 1
	ChatContentText   int16 = 1
	ChatContentMaxLen       = 4000
)

const (
	NoticeTitleMaxRunes   = 200
	NoticeSummaryMaxRunes = 500
	TodoTitleMaxRunes     = 200
	TodoDescMaxRunes      = 2000
	RefPartMaxLen         = 128
	ClientMsgIDMaxLen     = 128
)

var (
	ErrNoticeInvalid        = errors.New("message: notice invalid")
	ErrNoticeNotFound       = errors.New("message: notice not found")
	ErrTodoInvalid          = errors.New("message: todo invalid")
	ErrTodoNotFound         = errors.New("message: todo not found")
	ErrTodoStatusConflict   = errors.New("message: todo status conflict")
	ErrChatInvalid          = errors.New("message: chat invalid")
	ErrChatSelf             = errors.New("message: chat self conversation is not allowed")
	ErrConversationNotFound = errors.New("message: chat conversation not found")
	ErrDirectoryUnavailable = errors.New("message: principal directory unavailable")
	ErrPrincipalNotFound    = errors.New("message: principal not found")
	ErrPrincipalDisabled    = errors.New("message: principal disabled")
)

var clientMsgIDRE = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// RecipientTypeName 返回 API/WS 稳定类型名；未知返回空串。
func RecipientTypeName(v int16) string {
	switch v {
	case RecipientAdmin:
		return PrincipalAdmin
	case RecipientUser:
		return PrincipalUser
	default:
		return ""
	}
}

// ParseRecipientType 解析 API/WS 类型名。
func ParseRecipientType(s string) (int16, bool) {
	switch s {
	case PrincipalAdmin:
		return RecipientAdmin, true
	case PrincipalUser:
		return RecipientUser, true
	default:
		return 0, false
	}
}

func LevelName(v int16) string {
	switch v {
	case LevelInfo:
		return "info"
	case LevelWarning:
		return "warning"
	case LevelUrgent:
		return "urgent"
	default:
		return ""
	}
}

func ParseLevel(s string) (int16, bool) {
	switch s {
	case "info":
		return LevelInfo, true
	case "warning":
		return LevelWarning, true
	case "urgent":
		return LevelUrgent, true
	default:
		return 0, false
	}
}

func TodoStatusName(v int16) string {
	switch v {
	case TodoStatusOpen:
		return "open"
	case TodoStatusDone:
		return "done"
	case TodoStatusCancelled:
		return "cancelled"
	default:
		return ""
	}
}

func ParseTodoStatus(s string) (int16, bool) {
	switch s {
	case "open":
		return TodoStatusOpen, true
	case "done":
		return TodoStatusDone, true
	case "cancelled":
		return TodoStatusCancelled, true
	default:
		return 0, false
	}
}

func TodoPriorityName(v int16) string {
	switch v {
	case TodoPriorityLow:
		return "low"
	case TodoPriorityNormal:
		return "normal"
	case TodoPriorityHigh:
		return "high"
	default:
		return ""
	}
}

func ParseTodoPriority(s string) (int16, bool) {
	switch s {
	case "low":
		return TodoPriorityLow, true
	case "normal":
		return TodoPriorityNormal, true
	case "high":
		return TodoPriorityHigh, true
	default:
		return 0, false
	}
}

// Notice 是通知收件记录。
type Notice struct {
	ID            string
	RecipientType int16
	RecipientID   string
	Title         string
	Summary       string
	Level         int16
	RefType       string
	RefID         string
	SourceModule  string
	SourceID      string
	DedupeKey     string // 必填幂等键（同收件人下唯一；重复请求复用原记录）
	ReadAt        *time.Time
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Todo 是待办聚合根（version 乐观锁）。
type Todo struct {
	ID           string
	AssigneeType int16
	AssigneeID   string
	Title        string
	Description  string
	Status       int16
	Priority     int16
	DueAt        *time.Time
	RefType      string
	RefID        string
	SourceModule string
	SourceID     string
	DedupeKey    string // 必填幂等键（同负责人下唯一；重复请求复用原记录）
	Version      int
	CompletedAt  *time.Time
	CreatedBy    string
	UpdatedBy    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ChatConversation 是 1:1 会话聚合。
type ChatConversation struct {
	ID            string
	Kind          int16
	DirectKey     string
	LastSeq       int64
	LastMessageAt *time.Time
	CreatedByType int16
	CreatedByID   string
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ChatMember 是会话成员与已读游标。
type ChatMember struct {
	ID             string
	ConversationID string
	MemberType     int16
	MemberID       string
	LastReadSeq    int64
	JoinedAt       time.Time
	CreatedBy      string
	UpdatedBy      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ChatMessage 是会话消息。
type ChatMessage struct {
	ID             string
	ConversationID string
	Seq            int64
	SenderType     int16
	SenderID       string
	ClientMsgID    string
	ContentType    int16
	Body           string
	CreatedBy      string
	UpdatedBy      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ConversationView 是会话列表投影（对端 + 最后消息 + 未读数）。
type ConversationView struct {
	Conversation *ChatConversation
	PeerType     int16
	PeerID       string
	LastMessage  *ChatMessage
	Unread       int64
}

func trimmedRunes(raw string, max int) (string, bool) {
	s := strings.TrimSpace(raw)
	if max > 0 && utf8.RuneCountInString(s) > max {
		return "", false
	}
	return s, true
}

// NormalizeRequired 去空白并校验非空且不超过 max 个 rune。
func NormalizeRequired(raw string, max int) (string, bool) {
	s, ok := trimmedRunes(raw, max)
	return s, ok && s != ""
}

// NormalizeOptional 去空白并校验长度（允许空）。
func NormalizeOptional(raw string, max int) (string, bool) {
	return trimmedRunes(raw, max)
}

// NormalizeRef 校验关联目标：type 为空时 id 也必须为空；长度受限。
func NormalizeRef(refType, refID string) (string, string, bool) {
	t := strings.TrimSpace(refType)
	i := strings.TrimSpace(refID)
	if len(t) > RefPartMaxLen || len(i) > RefPartMaxLen {
		return "", "", false
	}
	if t == "" && i != "" {
		return "", "", false
	}
	return t, i, true
}

// NormalizeClientMsgID 校验客户端幂等 ID（非空、安全字符、≤128）。
func NormalizeClientMsgID(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > ClientMsgIDMaxLen || !clientMsgIDRE.MatchString(s) {
		return "", false
	}
	return s, true
}

// ParseChatContentType 解析消息内容类型（首版仅 text）。
func ParseChatContentType(s string) (int16, bool) {
	if s == ContentTypeText {
		return ChatContentText, true
	}
	return 0, false
}

// ChatContentTypeName 返回内容类型名。
func ChatContentTypeName(v int16) string {
	if v == ChatContentText {
		return ContentTypeText
	}
	return ""
}

// DirectKey 返回 1:1 直接会话唯一键（类型+ID 排序；仅 ID，不含 PII）。
func DirectKey(t1 int16, id1 string, t2 int16, id2 string) string {
	a := RecipientTypeName(t1) + ":" + id1
	b := RecipientTypeName(t2) + ":" + id2
	if a <= b {
		return a + "|" + b
	}
	return b + "|" + a
}

// Complete 置为 done（open→done；done 幂等；cancelled 冲突）。
func (t *Todo) Complete(now time.Time, actor string) (bool, error) {
	switch t.Status {
	case TodoStatusDone:
		return false, nil
	case TodoStatusOpen:
	default:
		return false, ErrTodoStatusConflict
	}
	at := now.UTC()
	t.Status = TodoStatusDone
	t.Version++
	t.CompletedAt = &at
	t.UpdatedAt = at
	t.UpdatedBy = actor
	return true, nil
}

// Cancel 置为 cancelled（open→cancelled；cancelled 幂等；done 冲突）。
func (t *Todo) Cancel(now time.Time, actor string) (bool, error) {
	switch t.Status {
	case TodoStatusCancelled:
		return false, nil
	case TodoStatusOpen:
	default:
		return false, ErrTodoStatusConflict
	}
	at := now.UTC()
	t.Status = TodoStatusCancelled
	t.Version++
	t.CompletedAt = &at
	t.UpdatedAt = at
	t.UpdatedBy = actor
	return true, nil
}

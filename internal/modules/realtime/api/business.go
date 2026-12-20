// business.go：通用 WS 业务消息格式、Publisher 契约与 realtime 自身命令 kind
// （ws-protocol §3.1/§3.2）。消息中心内置 kind/data 由 owner 模块
// message/api/ws 唯一定义；业务代码只引用各 owner 常量，禁止手写/复制 kind。
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// Ref 是内部跳转/关联目标（客户端按白名单映射，不放任意 URL）。
type Ref struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
}

// Message 是 type=message 帧的业务 payload（字段见 ws-protocol §3.1）。
type Message struct {
	Kind          string          `json:"kind"`
	ID            string          `json:"id,omitempty"`
	Data          json.RawMessage `json:"data"`
	Ref           *Ref            `json:"ref,omitempty"`
	SchemaVersion int             `json:"-"` // 信封 schema_version；<=0 按 1
}

// Publisher 是服务端业务消息发布端口（注册名 realtime.Publisher）：
// 单机走本地 surface、多机走 Redis 广播；保留两级 ACL 与投递指标。
type Publisher interface {
	// Publish 向 channel 发布业务消息，返回信封事件 ID。
	// 校验失败返回 ErrInvalidMessage；传输失败返回 ErrPublishFailed（multi fail-closed、不回退本地；调用方不回滚业务、不重试）。
	Publish(ctx context.Context, channel string, msg Message) (eventID string, err error)
}

// KindCommandInvoke 是服务端→客户端即时指令（即发即弃；见 ws-protocol §3.1）。
const KindCommandInvoke = "realtime.command.invoke"

// 业务消息校验错误（调用方用 errors.Is 判定；细节文本仅排障，不作逻辑分支）。
var (
	ErrInvalidMessage = errors.New("realtime: invalid business message")
	ErrPublishFailed  = errors.New("realtime: business message publish failed")
)

const (
	businessKindMaxLen  = 128
	businessIDMaxLen    = 128
	businessRefTypeMax  = 128
	businessRefIDMaxLen = 128
)

var businessKindRE = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*){1,3}$`)

func invalidMessage(detail string) error {
	return &messageError{sentinel: ErrInvalidMessage, detail: detail}
}

// messageError 保留哨兵可判定性并带排障细节。
type messageError struct {
	sentinel error
	detail   string
}

func (e *messageError) Error() string { return e.sentinel.Error() + ": " + e.detail }
func (e *messageError) Unwrap() error { return e.sentinel }

// Normalize 校验并返回规范化后的 Message（空/null data → {}；schema 默认 1）。
func (m Message) Normalize() (Message, error) {
	if len(m.Kind) == 0 || len(m.Kind) > businessKindMaxLen || !businessKindRE.MatchString(m.Kind) {
		return Message{}, invalidMessage("kind must be 2-4 lowercase dot segments (<=128)")
	}
	if len(m.ID) > businessIDMaxLen {
		return Message{}, invalidMessage("id too long")
	}
	if (strings.HasPrefix(m.Kind, "message.") || m.Kind == KindCommandInvoke) && m.ID == "" {
		return Message{}, invalidMessage("id is required for built-in kinds")
	}
	if m.Ref != nil {
		if m.Ref.Type == "" || len(m.Ref.Type) > businessRefTypeMax || len(m.Ref.ID) > businessRefIDMaxLen {
			return Message{}, invalidMessage("invalid ref")
		}
	}
	data := bytes.TrimSpace(m.Data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		data = []byte("{}")
	}
	if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
		return Message{}, invalidMessage("data must be a JSON object")
	}
	m.Data = data
	if m.SchemaVersion <= 0 {
		m.SchemaVersion = 1
	}
	return m, nil
}

// center_chat.go：消息中心 1:1 聊天共享面（DTO/游标页 + admin/client 共用
// 查询/发送/已读逻辑；两侧 handler 只保留各接入面 Swagger 注解与主体类型）。
package adapters

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	messageapi "github.com/netyilei/netyadmin/internal/modules/message/api"
	msgapp "github.com/netyilei/netyadmin/internal/modules/message/application"
	msgdomain "github.com/netyilei/netyadmin/internal/modules/message/domain"
)

func centerActorID(c *gin.Context) string { return transport.PrincipalFrom(c).ID }

type centerPeerDTO struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Username  string `json:"username"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
}

type centerChatMessageDTO struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Seq            int64     `json:"seq"`
	SenderType     string    `json:"sender_type"`
	SenderID       string    `json:"sender_id"`
	ClientMsgID    string    `json:"client_msg_id"`
	ContentType    string    `json:"content_type"`
	Body           string    `json:"body"`
	CreatedAt      time.Time `json:"created_at"`
}

func centerChatMessageDTOOf(m *msgdomain.ChatMessage) centerChatMessageDTO {
	return centerChatMessageDTO{
		ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq,
		SenderType: msgdomain.RecipientTypeName(m.SenderType), SenderID: m.SenderID,
		ClientMsgID: m.ClientMsgID, ContentType: msgdomain.ChatContentTypeName(m.ContentType),
		Body: m.Body, CreatedAt: m.CreatedAt,
	}
}

func centerChatMessageDTOFromAPI(m messageapi.ChatMessage) centerChatMessageDTO {
	return centerChatMessageDTO{
		ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq,
		SenderType: m.SenderType, SenderID: m.SenderID, ClientMsgID: m.ClientMsgID,
		ContentType: m.ContentType, Body: m.Body, CreatedAt: m.CreatedAt,
	}
}

type centerConversationDTO struct {
	ConversationID string                `json:"conversation_id"`
	Peer           centerPeerDTO         `json:"peer"`
	LastMessage    *centerChatMessageDTO `json:"last_message"`
	Unread         int64                 `json:"unread"`
	CreatedAt      time.Time             `json:"created_at"`
	UpdatedAt      time.Time             `json:"updated_at"`
}

func centerConversationDTOsOf(list []*msgapp.ConversationSummary) []centerConversationDTO {
	out := make([]centerConversationDTO, 0, len(list))
	for _, item := range list {
		dto := centerConversationDTO{
			ConversationID: item.Conversation.ID,
			Peer: centerPeerDTO{
				Type: item.Peer.Type, ID: item.Peer.ID, Username: item.Peer.Username,
				Name: item.Peer.Name, AvatarURL: item.Peer.AvatarURL,
			},
			Unread:    item.Unread,
			CreatedAt: item.Conversation.CreatedAt, UpdatedAt: item.Conversation.UpdatedAt,
		}
		if item.LastMessage != nil {
			lm := centerChatMessageDTOOf(item.LastMessage)
			dto.LastMessage = &lm
		}
		out = append(out, dto)
	}
	return out
}

// centerChatMessagePage 是聊天历史游标分页响应：messages 按 seq 升序展示；
// has_more=true 时 next_before_seq=本页最早消息的 seq（作为下一页 before_seq
// 请求更早消息）；has_more=false 时 next_before_seq=0。
type centerChatMessagePage struct {
	Messages      []centerChatMessageDTO `json:"messages"`
	HasMore       bool                   `json:"has_more"`
	NextBeforeSeq int64                  `json:"next_before_seq"`
}

// bindBeforeSeq 解析 before_seq 游标（缺省/0=最新页；负数/非法=400）。
func bindBeforeSeq(c *gin.Context) (int64, bool) {
	raw := c.Query("before_seq")
	if raw == "" {
		return 0, true
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// chatMessagePageOf 组装游标分页响应（repo DESC → 响应 ASC）。
func chatMessagePageOf(desc []*msgdomain.ChatMessage) centerChatMessagePage {
	out := make([]centerChatMessageDTO, 0, len(desc))
	for i := len(desc) - 1; i >= 0; i-- {
		out = append(out, centerChatMessageDTOOf(desc[i]))
	}
	return centerChatMessagePage{Messages: out}
}

type centerSendMessageRequest struct {
	ClientMsgID string `json:"client_msg_id" validate:"required"`
	ContentType string `json:"content_type"`
	Body        string `json:"body" validate:"required"`
}

type centerMarkReadRequest struct {
	LastReadSeq int64 `json:"last_read_seq"`
}

// centerListConversationsHandler 会话列表共享实现（principalType 区分 admin|user）。
func centerListConversationsHandler(chat *msgapp.ChatService, principalType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, size := transport.BindPage(c)
		list, total, err := chat.ListConversations(c.Request.Context(), principalType, centerActorID(c),
			transport.Offset(page, size), size)
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, transport.NewPage(centerConversationDTOsOf(list), total, page, size))
	}
}

// centerListMessagesHandler 会话消息列表共享实现（before_seq 游标向更早翻页）。
func centerListMessagesHandler(chat *msgapp.ChatService, principalType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		beforeSeq, ok := bindBeforeSeq(c)
		if !ok {
			transport.Fail(c, errorx.New(errorx.CodeValidationFailed, "reason", "before_seq"))
			return
		}
		_, size := transport.BindPage(c)
		list, hasMore, err := chat.ListMessages(c.Request.Context(), principalType, centerActorID(c),
			c.Param("id"), beforeSeq, size)
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		page := chatMessagePageOf(list)
		page.HasMore = hasMore
		if hasMore && len(page.Messages) > 0 {
			page.NextBeforeSeq = page.Messages[0].Seq
		}
		transport.OK(c, page)
	}
}

// centerSendMessageHandler 发送消息共享实现（client_msg_id 幂等）。
func centerSendMessageHandler(chat *msgapp.ChatService, principalType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req centerSendMessageRequest
		if !transport.Bind(c, &req) {
			return
		}
		ct := req.ContentType
		if ct == "" {
			ct = msgdomain.ContentTypeText
		}
		msg, err := chat.SendMessage(c.Request.Context(), messageapi.SendMessageInput{
			ConversationID: c.Param("id"), SenderType: principalType, SenderID: centerActorID(c),
			ClientMsgID: req.ClientMsgID, ContentType: ct, Body: req.Body,
		})
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, centerChatMessageDTOFromAPI(msg))
	}
}

// centerMarkReadHandler 推进已读游标共享实现。
func centerMarkReadHandler(chat *msgapp.ChatService, principalType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req centerMarkReadRequest
		if !transport.Bind(c, &req) {
			return
		}
		id := centerActorID(c)
		if err := chat.MarkRead(c.Request.Context(), principalType, id, c.Param("id"), req.LastReadSeq, id); err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, gin.H{})
	}
}

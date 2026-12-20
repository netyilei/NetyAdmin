// clientapi_center.go：消息中心 C 端聊天端点（users JWT authed 组挂载；
// 实现收拢在 center_chat.go，本文件仅保留接入面注解与主体类型）。
package adapters

import (
	"github.com/gin-gonic/gin"

	// blank import 供 swag 解析 @Failure 注解引用（errorx.Envelope）
	_ "github.com/netyilei/netyadmin/internal/kernel/errorx"
	_ "github.com/netyilei/netyadmin/internal/kernel/transport"

	msgapp "github.com/netyilei/netyadmin/internal/modules/message/application"
	msgdomain "github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// ClientCenterDeps 是 C 端聊天依赖。
type ClientCenterDeps struct {
	Chat *msgapp.ChatService
}

// RegisterCenterClientRoutes 注册 C 端 1:1 聊天端点（能力门禁由 module 调用侧控制）。
func RegisterCenterClientRoutes(authed gin.IRouter, deps ClientCenterDeps) {
	g := authed.Group("/messages/chat/conversations")
	g.GET("", clientListConversationsHandler(deps))
	g.GET("/:id/messages", clientListMessagesHandler(deps))
	g.POST("/:id/messages", clientSendMessageHandler(deps))
	g.POST("/:id/read", clientMarkReadHandler(deps))
}

// @Summary 会话列表（当前用户）
// @Tags messages-client
// @ID message.client.chat.conversations.list
// @Param page query int false "页码"
// @Param page_size query int false "页大小"
// @Success 200 {object} errorx.Envelope{data=transport.Page}
// @Failure 401 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /client/v1/messages/chat/conversations [get]
func clientListConversationsHandler(deps ClientCenterDeps) gin.HandlerFunc {
	return centerListConversationsHandler(deps.Chat, msgdomain.PrincipalUser)
}

// @Summary 会话消息列表（before_seq 游标向更早翻页；响应按 seq 升序）
// @Tags messages-client
// @ID message.client.chat.messages.list
// @Param id path string true "会话 ID"
// @Param before_seq query int false "游标：取 seq 小于它的更早消息（缺省=最新页）"
// @Param page_size query int false "页大小（默认 20，最大 100）"
// @Success 200 {object} errorx.Envelope{data=centerChatMessagePage}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /client/v1/messages/chat/conversations/{id}/messages [get]
func clientListMessagesHandler(deps ClientCenterDeps) gin.HandlerFunc {
	return centerListMessagesHandler(deps.Chat, msgdomain.PrincipalUser)
}

// @Summary 发送聊天消息（client_msg_id 幂等）
// @Tags messages-client
// @ID message.client.chat.messages.send
// @Accept json
// @Param id path string true "会话 ID"
// @Param body body centerSendMessageRequest true "消息"
// @Success 200 {object} errorx.Envelope{data=centerChatMessageDTO}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /client/v1/messages/chat/conversations/{id}/messages [post]
func clientSendMessageHandler(deps ClientCenterDeps) gin.HandlerFunc {
	return centerSendMessageHandler(deps.Chat, msgdomain.PrincipalUser)
}

// @Summary 推进会话已读游标
// @Tags messages-client
// @ID message.client.chat.read
// @Accept json
// @Param id path string true "会话 ID"
// @Param body body centerMarkReadRequest true "最后已读 seq"
// @Success 200 {object} errorx.Envelope{data=object}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /client/v1/messages/chat/conversations/{id}/read [post]
func clientMarkReadHandler(deps ClientCenterDeps) gin.HandlerFunc {
	return centerMarkReadHandler(deps.Chat, msgdomain.PrincipalUser)
}

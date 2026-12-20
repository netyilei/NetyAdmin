// adminapi_center.go：消息中心管理端 API（通知/待办/1:1 聊天 + 汇总）。
package adapters

import (
	"time"

	"github.com/gin-gonic/gin"

	// blank import 供 swag 解析 @Failure 注解引用（errorx.Envelope）
	_ "github.com/netyilei/netyadmin/internal/kernel/errorx"

	"github.com/netyilei/netyadmin/internal/kernel/transport"
	messageapi "github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/api/keys"
	msgdomain "github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// RegisterCenterAdminRoutes 注册消息中心管理端端点（能力门禁在路由级）。
func RegisterCenterAdminRoutes(authed gin.IRouter, deps Deps) {
	authzMW := transport.AuthzMiddleware(deps.Authorizer, transport.PrincipalFrom, deps.OnDeny)
	secured := func(perm string, h gin.HandlerFunc) []gin.HandlerFunc {
		return transport.Secured(authzMW, perm, h)
	}
	capOn := deps.CapabilityEnabled
	if capOn == nil {
		capOn = func(string) bool { return true }
	}
	hasAny := capOn("message.notice") || capOn("message.todo") || capOn("message.chat")
	if hasAny {
		authed.GET("/message/center/summary", secured(keys.PermCenterSummary, centerSummaryHandler(deps))...)
	}
	if capOn("message.notice") {
		g := authed.Group("/message/notices")
		g.GET("", secured(keys.PermNoticeList, listNoticesHandler(deps))...)
		g.POST("/read-all", secured(keys.PermNoticeRead, markAllNoticesReadHandler(deps))...)
		g.POST("/:id/read", secured(keys.PermNoticeRead, markNoticeReadHandler(deps))...)
	}
	if capOn("message.todo") {
		g := authed.Group("/message/todos")
		g.GET("", secured(keys.PermTodoList, listTodosHandler(deps))...)
		g.POST("/:id/complete", secured(keys.PermTodoWrite, completeTodoHandler(deps))...)
		g.POST("/:id/cancel", secured(keys.PermTodoWrite, cancelTodoHandler(deps))...)
	}
	if capOn("message.chat") {
		g := authed.Group("/message/chat/conversations")
		g.GET("", secured(keys.PermChatList, listConversationsHandler(deps))...)
		g.POST("", secured(keys.PermChatWrite, ensureConversationHandler(deps))...)
		g.GET("/:id/messages", secured(keys.PermChatList, listChatMessagesHandler(deps))...)
		g.POST("/:id/messages", secured(keys.PermChatWrite, sendChatMessageHandler(deps))...)
		g.POST("/:id/read", secured(keys.PermChatWrite, markChatReadHandler(deps))...)
	}
}

type centerNoticeDTO struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Summary      string     `json:"summary"`
	Level        string     `json:"level"`
	RefType      string     `json:"ref_type"`
	RefID        string     `json:"ref_id"`
	SourceModule string     `json:"source_module"`
	SourceID     string     `json:"source_id"`
	IsRead       bool       `json:"is_read"`
	ReadAt       *time.Time `json:"read_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

func centerNoticeDTOOf(n *msgdomain.Notice) centerNoticeDTO {
	return centerNoticeDTO{
		ID: n.ID, Title: n.Title, Summary: n.Summary, Level: msgdomain.LevelName(n.Level),
		RefType: n.RefType, RefID: n.RefID, SourceModule: n.SourceModule, SourceID: n.SourceID,
		IsRead: n.ReadAt != nil, ReadAt: n.ReadAt, CreatedAt: n.CreatedAt,
	}
}

type centerTodoDTO struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Description  string     `json:"description"`
	Status       string     `json:"status"`
	Priority     string     `json:"priority"`
	DueAt        *time.Time `json:"due_at"`
	RefType      string     `json:"ref_type"`
	RefID        string     `json:"ref_id"`
	SourceModule string     `json:"source_module"`
	SourceID     string     `json:"source_id"`
	Version      int        `json:"version"`
	CompletedAt  *time.Time `json:"completed_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func centerTodoDTOOf(t *msgdomain.Todo) centerTodoDTO {
	return centerTodoDTO{
		ID: t.ID, Title: t.Title, Description: t.Description,
		Status: msgdomain.TodoStatusName(t.Status), Priority: msgdomain.TodoPriorityName(t.Priority),
		DueAt: t.DueAt, RefType: t.RefType, RefID: t.RefID, SourceModule: t.SourceModule,
		SourceID: t.SourceID, Version: t.Version, CompletedAt: t.CompletedAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

// @Summary 消息中心汇总（未读通知/未完成待办/未读聊天）
// @Tags message
// @ID admin.message.center.summary
// @Success 200 {object} errorx.Envelope{data=object}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/center/summary [get]
func centerSummaryHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		pid := centerActorID(c)
		capOn := deps.CapabilityEnabled
		if capOn == nil {
			capOn = func(string) bool { return true }
		}
		var noticeUnread, todoOpen, chatUnread int64
		var err error
		if capOn("message.notice") && deps.Notice != nil {
			noticeUnread, err = deps.Notice.UnreadCount(ctx, msgdomain.RecipientAdmin, pid)
			if err != nil {
				transport.FailOf(c, mapMessageError(err))
				return
			}
		}
		if capOn("message.todo") && deps.Todo != nil {
			todoOpen, err = deps.Todo.OpenCount(ctx, msgdomain.RecipientAdmin, pid)
			if err != nil {
				transport.FailOf(c, mapMessageError(err))
				return
			}
		}
		if capOn("message.chat") && deps.Chat != nil {
			chatUnread, err = deps.Chat.UnreadCount(ctx, msgdomain.PrincipalAdmin, pid)
			if err != nil {
				transport.FailOf(c, mapMessageError(err))
				return
			}
		}
		transport.OK(c, gin.H{
			"notice_unread": noticeUnread, "todo_open": todoOpen, "chat_unread": chatUnread,
			"total": noticeUnread + todoOpen + chatUnread,
			"available": gin.H{
				"notice": capOn("message.notice"), "todo": capOn("message.todo"), "chat": capOn("message.chat"),
			},
		})
	}
}

// @Summary 通知列表（当前管理员）
// @Tags message
// @ID admin.message.notices.list
// @Param page query int false "页码"
// @Param page_size query int false "页大小"
// @Success 200 {object} errorx.Envelope{data=transport.Page}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/notices [get]
func listNoticesHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, size := transport.BindPage(c)
		list, total, err := deps.Notice.List(c.Request.Context(), msgdomain.RecipientAdmin, centerActorID(c),
			transport.Offset(page, size), size)
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		out := make([]centerNoticeDTO, 0, len(list))
		for _, n := range list {
			out = append(out, centerNoticeDTOOf(n))
		}
		transport.OK(c, transport.NewPage(out, total, page, size))
	}
}

// @Summary 标记通知已读
// @Tags message
// @ID admin.message.notices.read
// @Param id path string true "通知 ID"
// @Success 200 {object} errorx.Envelope{data=object}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/notices/{id}/read [post]
func markNoticeReadHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := deps.Notice.MarkRead(c.Request.Context(), msgdomain.RecipientAdmin, centerActorID(c), c.Param("id"), centerActorID(c)); err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, gin.H{})
	}
}

// @Summary 通知全部已读
// @Tags message
// @ID admin.message.notices.read_all
// @Success 200 {object} errorx.Envelope{data=object}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/notices/read-all [post]
func markAllNoticesReadHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		n, err := deps.Notice.MarkAllRead(c.Request.Context(), msgdomain.RecipientAdmin, centerActorID(c), centerActorID(c))
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, gin.H{"marked": n})
	}
}

// @Summary 待办列表（默认 open）
// @Tags message
// @ID admin.message.todos.list
// @Param status query string false "open|done|cancelled|all"
// @Param page query int false "页码"
// @Param page_size query int false "页大小"
// @Success 200 {object} errorx.Envelope{data=transport.Page}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/todos [get]
func listTodosHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, size := transport.BindPage(c)
		var status *int16
		switch raw := c.Query("status"); raw {
		case "", "open":
			v := msgdomain.TodoStatusOpen
			status = &v
		case "all":
			status = nil
		default:
			v, ok := msgdomain.ParseTodoStatus(raw)
			if !ok {
				transport.FailOf(c, mapMessageError(msgdomain.ErrTodoInvalid))
				return
			}
			status = &v
		}
		list, total, err := deps.Todo.List(c.Request.Context(), msgdomain.RecipientAdmin, centerActorID(c), status,
			transport.Offset(page, size), size)
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		out := make([]centerTodoDTO, 0, len(list))
		for _, t := range list {
			out = append(out, centerTodoDTOOf(t))
		}
		transport.OK(c, transport.NewPage(out, total, page, size))
	}
}

// @Summary 完成待办
// @Tags message
// @ID admin.message.todos.complete
// @Param id path string true "待办 ID"
// @Success 200 {object} errorx.Envelope{data=centerTodoDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/todos/{id}/complete [post]
func completeTodoHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		t, err := deps.Todo.CompleteOwned(c.Request.Context(), c.Param("id"), centerActorID(c), centerActorID(c))
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, centerTodoDTOOf(t))
	}
}

// @Summary 取消待办
// @Tags message
// @ID admin.message.todos.cancel
// @Param id path string true "待办 ID"
// @Success 200 {object} errorx.Envelope{data=centerTodoDTO}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/todos/{id}/cancel [post]
func cancelTodoHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		t, err := deps.Todo.CancelOwned(c.Request.Context(), c.Param("id"), centerActorID(c), centerActorID(c))
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, centerTodoDTOOf(t))
	}
}

// @Summary 会话列表（当前管理员）
// @Tags message
// @ID admin.message.chat.conversations.list
// @Param page query int false "页码"
// @Param page_size query int false "页大小"
// @Success 200 {object} errorx.Envelope{data=transport.Page}
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/chat/conversations [get]
func listConversationsHandler(deps Deps) gin.HandlerFunc {
	return centerListConversationsHandler(deps.Chat, msgdomain.PrincipalAdmin)
}

type centerEnsureConversationRequest struct {
	PeerType string `json:"peer_type" validate:"required"`
	PeerID   string `json:"peer_id" validate:"required"`
}

// @Summary 确保/创建 1:1 会话
// @Tags message
// @ID admin.message.chat.conversations.ensure
// @Accept json
// @Param body body centerEnsureConversationRequest true "对端"
// @Success 200 {object} errorx.Envelope{data=object}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 409 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/chat/conversations [post]
func ensureConversationHandler(deps Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req centerEnsureConversationRequest
		if !transport.Bind(c, &req) {
			return
		}
		id, err := deps.Chat.EnsureDirect(c.Request.Context(), messageapi.EnsureDirectInput{
			ActorType: msgdomain.PrincipalAdmin, ActorID: centerActorID(c), PeerType: req.PeerType, PeerID: req.PeerID,
		})
		if err != nil {
			transport.FailOf(c, mapMessageError(err))
			return
		}
		transport.OK(c, gin.H{"conversation_id": id})
	}
}

// @Summary 会话消息列表（before_seq 游标向更早翻页；响应按 seq 升序）
// @Tags message
// @ID admin.message.chat.messages.list
// @Param id path string true "会话 ID"
// @Param before_seq query int false "游标：取 seq 小于它的更早消息（缺省=最新页）"
// @Param page_size query int false "页大小（默认 20，最大 100）"
// @Success 200 {object} errorx.Envelope{data=centerChatMessagePage}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/chat/conversations/{id}/messages [get]
func listChatMessagesHandler(deps Deps) gin.HandlerFunc {
	return centerListMessagesHandler(deps.Chat, msgdomain.PrincipalAdmin)
}

// @Summary 发送聊天消息（client_msg_id 幂等）
// @Tags message
// @ID admin.message.chat.messages.send
// @Accept json
// @Param id path string true "会话 ID"
// @Param body body centerSendMessageRequest true "消息"
// @Success 200 {object} errorx.Envelope{data=centerChatMessageDTO}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/chat/conversations/{id}/messages [post]
func sendChatMessageHandler(deps Deps) gin.HandlerFunc {
	return centerSendMessageHandler(deps.Chat, msgdomain.PrincipalAdmin)
}

// @Tags message
// @ID admin.message.chat.read
// @Accept json
// @Param id path string true "会话 ID"
// @Param body body centerMarkReadRequest true "最后已读 seq"
// @Success 200 {object} errorx.Envelope{data=object}
// @Failure 400 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Failure 503 {object} errorx.Envelope
// @Router /admin/v1/message/chat/conversations/{id}/read [post]
func markChatReadHandler(deps Deps) gin.HandlerFunc {
	return centerMarkReadHandler(deps.Chat, msgdomain.PrincipalAdmin)
}

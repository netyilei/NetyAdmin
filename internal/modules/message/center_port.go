// center_port.go：消息中心端口实现（api.Notice/Todo/Chat → application 服务）。
package message

import (
	"context"
	"errors"
	"fmt"

	"github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/application"
	"github.com/netyilei/netyadmin/internal/modules/message/domain"
)

func centerError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, domain.ErrNoticeInvalid), errors.Is(err, domain.ErrTodoInvalid):
		return fmt.Errorf("%w: %s", api.ErrInvalidInput, err.Error())
	case errors.Is(err, domain.ErrNoticeNotFound):
		return fmt.Errorf("%w: %s", api.ErrNoticeNotFound, err.Error())
	case errors.Is(err, domain.ErrTodoNotFound):
		return fmt.Errorf("%w: %s", api.ErrTodoNotFound, err.Error())
	case errors.Is(err, domain.ErrTodoStatusConflict):
		return fmt.Errorf("%w: %s", api.ErrTodoStatusConflict, err.Error())
	case errors.Is(err, domain.ErrChatInvalid):
		return fmt.Errorf("%w: %s", api.ErrChatInvalid, err.Error())
	case errors.Is(err, domain.ErrChatSelf):
		return fmt.Errorf("%w: %s", api.ErrChatSelf, err.Error())
	case errors.Is(err, domain.ErrConversationNotFound):
		return fmt.Errorf("%w: %s", api.ErrConversationNotFound, err.Error())
	case errors.Is(err, domain.ErrDirectoryUnavailable):
		return api.ErrDirectoryUnavailable
	case errors.Is(err, domain.ErrPrincipalNotFound):
		return api.ErrPrincipalNotFound
	case errors.Is(err, domain.ErrNotReady):
		return api.ErrNotReady
	}
	return err
}

type noticePort struct{ svc *application.NoticeService }

var _ api.Notice = noticePort{}

func (p noticePort) Create(ctx context.Context, in api.NoticeInput) ([]string, error) {
	ids, err := p.svc.Create(ctx, in)
	if err != nil {
		return ids, centerError(err)
	}
	return ids, nil
}

type todoPort struct{ svc *application.TodoService }

var _ api.Todo = todoPort{}

func (p todoPort) Create(ctx context.Context, in api.TodoInput) (string, error) {
	id, err := p.svc.Create(ctx, in)
	if err != nil {
		return "", centerError(err)
	}
	return id, nil
}

func (p todoPort) Complete(ctx context.Context, id string) error {
	return centerError(p.svc.Complete(ctx, id, "system"))
}

func (p todoPort) Cancel(ctx context.Context, id string) error {
	return centerError(p.svc.Cancel(ctx, id, "system"))
}

type chatPort struct{ svc *application.ChatService }

var _ api.Chat = chatPort{}

func (p chatPort) EnsureDirect(ctx context.Context, in api.EnsureDirectInput) (string, error) {
	id, err := p.svc.EnsureDirect(ctx, in)
	if err != nil {
		return "", centerError(err)
	}
	return id, nil
}

func (p chatPort) SendMessage(ctx context.Context, in api.SendMessageInput) (api.ChatMessage, error) {
	msg, err := p.svc.SendMessage(ctx, in)
	if err != nil {
		return api.ChatMessage{}, centerError(err)
	}
	return msg, nil
}

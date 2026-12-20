// todo.go：待办子域（幂等创建、open→done/cancelled 状态机、版本乐观锁、WS 推送）。
package application

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/api/ws"
	"github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// TodoRepo 是待办持久化契约（adapters 实现）。
type TodoRepo interface {
	Create(ctx context.Context, t *domain.Todo) (created bool, existingID string, err error)
	Get(ctx context.Context, id string) (*domain.Todo, error)
	ListByAssignee(ctx context.Context, assigneeType int16, assigneeID string, status *int16, offset, limit int) ([]*domain.Todo, int64, error)
	OpenCount(ctx context.Context, assigneeType int16, assigneeID string) (int64, error)
	UpdateStatus(ctx context.Context, t *domain.Todo, expectedVersion int, expectedStatus int16) (bool, error)
}

// TodoService 是待办应用服务。
type TodoService struct {
	base centerBase
	repo TodoRepo
}

func NewTodoService(log *slog.Logger) *TodoService {
	return &TodoService{base: newCenterBase(log)}
}

func (s *TodoService) AttachRepo(repo TodoRepo) { s.repo = repo }
func (s *TodoService) SetPublisher(p Publisher) { s.base.setPublisher(p) }

func (s *TodoService) ready() error {
	if s.repo == nil {
		return domain.ErrNotReady
	}
	return nil
}

// Create 创建待办（dedupe_key 冲突复用原记录，不重复推送）。
func (s *TodoService) Create(ctx context.Context, in api.TodoInput) (string, error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	at, ok := domain.ParseRecipientType(in.AssigneeType)
	if !ok {
		return "", fmt.Errorf("%w: assignee_type", domain.ErrTodoInvalid)
	}
	aid, ok := domain.NormalizeRequired(in.AssigneeID, 128)
	if !ok {
		return "", fmt.Errorf("%w: assignee_id", domain.ErrTodoInvalid)
	}
	title, ok := domain.NormalizeRequired(in.Title, domain.TodoTitleMaxRunes)
	if !ok {
		return "", fmt.Errorf("%w: title", domain.ErrTodoInvalid)
	}
	desc, ok := domain.NormalizeOptional(in.Description, domain.TodoDescMaxRunes)
	if !ok {
		return "", fmt.Errorf("%w: description", domain.ErrTodoInvalid)
	}
	priority := domain.TodoPriorityNormal
	if in.Priority != "" {
		p, ok := domain.ParseTodoPriority(in.Priority)
		if !ok {
			return "", fmt.Errorf("%w: priority", domain.ErrTodoInvalid)
		}
		priority = p
	}
	var refType, refID string
	if in.Ref != nil {
		refType, refID, ok = domain.NormalizeRef(in.Ref.Type, in.Ref.ID)
		if !ok {
			return "", fmt.Errorf("%w: ref", domain.ErrTodoInvalid)
		}
	}
	sourceModule, ok := domain.NormalizeOptional(in.SourceModule, 128)
	if !ok {
		return "", fmt.Errorf("%w: source_module", domain.ErrTodoInvalid)
	}
	sourceID, ok := domain.NormalizeOptional(in.SourceID, 128)
	if !ok {
		return "", fmt.Errorf("%w: source_id", domain.ErrTodoInvalid)
	}
	dedupeKey, ok := domain.NormalizeRequired(in.DedupeKey, 256)
	if !ok {
		return "", fmt.Errorf("%w: dedupe_key required", domain.ErrTodoInvalid)
	}
	now := s.base.now().UTC()
	t := &domain.Todo{
		ID: s.base.ulid(), AssigneeType: at, AssigneeID: aid,
		Title: title, Description: desc, Status: domain.TodoStatusOpen, Priority: priority,
		DueAt: in.DueAt, RefType: refType, RefID: refID,
		SourceModule: sourceModule, SourceID: sourceID, DedupeKey: dedupeKey,
		Version: 1, CreatedBy: in.CreatedBy, UpdatedBy: in.CreatedBy,
		CreatedAt: now, UpdatedAt: now,
	}
	if t.DueAt != nil {
		dt := t.DueAt.UTC()
		t.DueAt = &dt
	}
	created, existingID, err := s.repo.Create(ctx, t)
	if err != nil {
		return "", err
	}
	id := t.ID
	if !created {
		if existingID == "" {
			return "", domain.ErrTodoNotFound
		}
		return existingID, nil
	}
	s.publishTodo(ctx, t, ws.KindTodoCreated, in.Ref)
	return id, nil
}

func (s *TodoService) Get(ctx context.Context, id string) (*domain.Todo, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	return s.repo.Get(ctx, id)
}

func (s *TodoService) List(ctx context.Context, assigneeType int16, assigneeID string, status *int16, offset, limit int) ([]*domain.Todo, int64, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	return s.repo.ListByAssignee(ctx, assigneeType, assigneeID, status, offset, limit)
}

func (s *TodoService) OpenCount(ctx context.Context, assigneeType int16, assigneeID string) (int64, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	return s.repo.OpenCount(ctx, assigneeType, assigneeID)
}

func (s *TodoService) Complete(ctx context.Context, id, actor string) error {
	_, err := s.transition(ctx, id, domain.TodoStatusDone, actor, "")
	return err
}

func (s *TodoService) Cancel(ctx context.Context, id, actor string) error {
	_, err := s.transition(ctx, id, domain.TodoStatusCancelled, actor, "")
	return err
}

// CompleteOwned/CancelOwned 管理端按归属人变更（单次 Get 同时完成归属校验与
// 状态迁移，返回更新后记录；他人待办按不存在处理防枚举——审计 #53 合并查询）。
func (s *TodoService) CompleteOwned(ctx context.Context, id, adminID, actor string) (*domain.Todo, error) {
	return s.transition(ctx, id, domain.TodoStatusDone, actor, adminID)
}

func (s *TodoService) CancelOwned(ctx context.Context, id, adminID, actor string) (*domain.Todo, error) {
	return s.transition(ctx, id, domain.TodoStatusCancelled, actor, adminID)
}

// transition 幂等状态迁移：CAS 冲突重读重试（同一目标态成功收敛）。
// ownerAdminID 非空时仅允许管理员本人待办（AssigneeType=admin 且 ID 匹配）。
func (s *TodoService) transition(ctx context.Context, id string, target int16, actor, ownerAdminID string) (*domain.Todo, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		t, err := s.repo.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if ownerAdminID != "" && (t.AssigneeType != domain.RecipientAdmin || t.AssigneeID != ownerAdminID) {
			return nil, domain.ErrTodoNotFound // 他人待办按不存在处理（防枚举）
		}
		oldVersion, oldStatus := t.Version, t.Status
		var changed bool
		switch target {
		case domain.TodoStatusDone:
			changed, err = t.Complete(s.base.now(), actor)
		case domain.TodoStatusCancelled:
			changed, err = t.Cancel(s.base.now(), actor)
		default:
			return nil, domain.ErrTodoStatusConflict
		}
		if err != nil {
			return nil, err
		}
		if !changed {
			return t, nil
		}
		ok, err := s.repo.UpdateStatus(ctx, t, oldVersion, oldStatus)
		if err != nil {
			return nil, err
		}
		if ok {
			var ref *api.Ref
			if t.RefType != "" {
				ref = &api.Ref{Type: t.RefType, ID: t.RefID}
			}
			s.publishTodo(ctx, t, ws.KindTodoUpdated, ref)
			return t, nil
		}
	}
	return nil, domain.ErrTodoStatusConflict
}

func (s *TodoService) publishTodo(ctx context.Context, t *domain.Todo, kind string, ref *api.Ref) {
	data := ws.TodoData{
		Title: t.Title, Status: domain.TodoStatusName(t.Status),
		Priority: domain.TodoPriorityName(t.Priority), DueAt: t.DueAt, Version: t.Version,
	}
	s.base.publishBusiness(ctx, recipientChannel(t.AssigneeType, t.AssigneeID), kind, t.ID, data, ref)
}

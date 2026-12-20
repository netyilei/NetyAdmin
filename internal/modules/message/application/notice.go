// notice.go：通知子域（创建/列表/已读/未计数；创建后 best-effort WS 推送）。
package application

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/api/ws"
	"github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// NoticeRepo 是通知持久化契约（adapters 实现）。
type NoticeRepo interface {
	Create(ctx context.Context, n *domain.Notice) (created bool, existingID string, err error)
	ListByRecipient(ctx context.Context, recipientType int16, recipientID string, offset, limit int) ([]*domain.Notice, int64, error)
	MarkRead(ctx context.Context, recipientType int16, recipientID, id string, now time.Time, actor string) error
	MarkAllRead(ctx context.Context, recipientType int16, recipientID string, now time.Time, actor string) (int64, error)
	UnreadCount(ctx context.Context, recipientType int16, recipientID string) (int64, error)
}

// NoticeService 是通知应用服务。
type NoticeService struct {
	base centerBase
	repo NoticeRepo
}

func NewNoticeService(log *slog.Logger) *NoticeService {
	return &NoticeService{base: newCenterBase(log)}
}

func (s *NoticeService) AttachRepo(repo NoticeRepo) { s.repo = repo }
func (s *NoticeService) SetPublisher(p Publisher)   { s.base.setPublisher(p) }

func (s *NoticeService) ready() error {
	if s.repo == nil {
		return domain.ErrNotReady
	}
	return nil
}

// Create 创建通知（每收件人一行；dedupe_key 冲突复用原记录，不重复推送）。
func (s *NoticeService) Create(ctx context.Context, in api.NoticeInput) ([]string, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	title, ok := domain.NormalizeRequired(in.Title, domain.NoticeTitleMaxRunes)
	if !ok {
		return nil, fmt.Errorf("%w: title", domain.ErrNoticeInvalid)
	}
	summary, ok := domain.NormalizeOptional(in.Summary, domain.NoticeSummaryMaxRunes)
	if !ok {
		return nil, fmt.Errorf("%w: summary", domain.ErrNoticeInvalid)
	}
	level := domain.LevelInfo
	if in.Level != "" {
		parsed, ok := domain.ParseLevel(in.Level)
		if !ok {
			return nil, fmt.Errorf("%w: level", domain.ErrNoticeInvalid)
		}
		level = parsed
	}
	ref := in.Ref
	var refType, refID string
	if ref != nil {
		refType, refID, ok = domain.NormalizeRef(ref.Type, ref.ID)
		if !ok {
			return nil, fmt.Errorf("%w: ref", domain.ErrNoticeInvalid)
		}
	}
	sourceModule, ok := domain.NormalizeOptional(in.SourceModule, 128)
	if !ok {
		return nil, fmt.Errorf("%w: source_module", domain.ErrNoticeInvalid)
	}
	sourceID, ok := domain.NormalizeOptional(in.SourceID, 128)
	if !ok {
		return nil, fmt.Errorf("%w: source_id", domain.ErrNoticeInvalid)
	}
	dedupeKey, ok := domain.NormalizeRequired(in.DedupeKey, 256)
	if !ok {
		return nil, fmt.Errorf("%w: dedupe_key required", domain.ErrNoticeInvalid)
	}
	if len(in.Recipients) == 0 {
		return nil, fmt.Errorf("%w: recipients required", domain.ErrNoticeInvalid)
	}
	type target struct {
		rt  int16
		rid string
	}
	targets := make([]target, 0, len(in.Recipients))
	seenTargets := map[string]bool{}
	for _, rc := range in.Recipients {
		rt, ok := domain.ParseRecipientType(rc.Type)
		if !ok {
			return nil, fmt.Errorf("%w: recipient type", domain.ErrNoticeInvalid)
		}
		rid, ok := domain.NormalizeRequired(rc.ID, 128)
		if !ok {
			return nil, fmt.Errorf("%w: recipient id", domain.ErrNoticeInvalid)
		}
		key := fmt.Sprintf("%d:%s", rt, rid)
		if seenTargets[key] {
			continue
		}
		seenTargets[key] = true
		targets = append(targets, target{rt: rt, rid: rid})
	}
	var publishRef *api.Ref
	if refType != "" {
		publishRef = &api.Ref{Type: refType, ID: refID}
	}
	now := s.base.now().UTC()
	ids := make([]string, 0, len(targets))
	seen := map[string]bool{}
	for _, tg := range targets {
		n := &domain.Notice{
			ID: s.base.ulid(), RecipientType: tg.rt, RecipientID: tg.rid,
			Title: title, Summary: summary, Level: level,
			RefType: refType, RefID: refID,
			SourceModule: sourceModule, SourceID: sourceID, DedupeKey: dedupeKey,
			CreatedBy: in.CreatedBy, UpdatedBy: in.CreatedBy,
			CreatedAt: now, UpdatedAt: now,
		}
		created, existingID, err := s.repo.Create(ctx, n)
		if err != nil {
			return ids, err
		}
		id := n.ID
		if !created {
			id = existingID
		}
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		if created {
			data := ws.NoticeData{Title: title, Summary: summary, Level: domain.LevelName(level)}
			s.base.publishBusiness(ctx, recipientChannel(tg.rt, tg.rid), ws.KindNoticeCreated, n.ID, data, publishRef)
		}
	}
	return ids, nil
}

func (s *NoticeService) List(ctx context.Context, recipientType int16, recipientID string, offset, limit int) ([]*domain.Notice, int64, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	return s.repo.ListByRecipient(ctx, recipientType, recipientID, offset, limit)
}

func (s *NoticeService) MarkRead(ctx context.Context, recipientType int16, recipientID, id, actor string) error {
	if err := s.ready(); err != nil {
		return err
	}
	return s.repo.MarkRead(ctx, recipientType, recipientID, id, s.base.now().UTC(), actor)
}

func (s *NoticeService) MarkAllRead(ctx context.Context, recipientType int16, recipientID, actor string) (int64, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	return s.repo.MarkAllRead(ctx, recipientType, recipientID, s.base.now().UTC(), actor)
}

func (s *NoticeService) UnreadCount(ctx context.Context, recipientType int16, recipientID string) (int64, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	return s.repo.UnreadCount(ctx, recipientType, recipientID)
}

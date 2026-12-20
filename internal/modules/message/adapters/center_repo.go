// center_repo.go：消息中心持久化（通知/待办/聊天；PG）。
package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/modules/message/application"
	"github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// NoticeRepo 实现 application.NoticeRepo。
type NoticeRepo struct{ pool *database.Pool }

func NewNoticeRepo(pool *database.Pool) *NoticeRepo { return &NoticeRepo{pool: pool} }

// TodoRepo 实现 application.TodoRepo。
type TodoRepo struct{ pool *database.Pool }

func NewTodoRepo(pool *database.Pool) *TodoRepo { return &TodoRepo{pool: pool} }

// ChatRepo 实现 application.ChatRepo。
type ChatRepo struct{ pool *database.Pool }

func NewChatRepo(pool *database.Pool) *ChatRepo { return &ChatRepo{pool: pool} }

var (
	_ application.NoticeRepo = (*NoticeRepo)(nil)
	_ application.TodoRepo   = (*TodoRepo)(nil)
	_ application.ChatRepo   = (*ChatRepo)(nil)
)

func noRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func ptrTime(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

func timeArg(v *time.Time) any {
	if v == nil {
		return nil
	}
	return *v
}

// nullableKey 把空 dedupe_key 落 NULL（部分唯一索引只在非空生效）。
func nullableKey(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// —— NoticeRepo ——

const noticeCols = `id, recipient_type, recipient_id, title, summary, level,
	ref_type, ref_id, source_module, source_id, dedupe_key, read_at,
	created_by, updated_by, created_at, updated_at`

func scanNotice(row interface{ Scan(...any) error }) (*domain.Notice, error) {
	var n domain.Notice
	var dedupe sql.NullString
	var readAt sql.NullTime
	if err := row.Scan(&n.ID, &n.RecipientType, &n.RecipientID, &n.Title, &n.Summary, &n.Level,
		&n.RefType, &n.RefID, &n.SourceModule, &n.SourceID, &dedupe, &readAt,
		&n.CreatedBy, &n.UpdatedBy, &n.CreatedAt, &n.UpdatedAt); err != nil {
		return nil, err
	}
	if dedupe.Valid {
		n.DedupeKey = dedupe.String
	}
	n.ReadAt = ptrTime(readAt)
	return &n, nil
}

func (r *NoticeRepo) Create(ctx context.Context, n *domain.Notice) (bool, string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `INSERT INTO message_notices
		(id, recipient_type, recipient_id, title, summary, level,
		 ref_type, ref_id, source_module, source_id, dedupe_key,
		 created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT DO NOTHING RETURNING id`,
		n.ID, n.RecipientType, n.RecipientID, n.Title, n.Summary, n.Level,
		n.RefType, n.RefID, n.SourceModule, n.SourceID, nullableKey(n.DedupeKey),
		n.CreatedBy, n.UpdatedBy, n.CreatedAt, n.UpdatedAt).Scan(&id)
	if err == nil {
		return true, id, nil
	}
	if !noRows(err) {
		return false, "", fmt.Errorf("message: create notice: %w", err)
	}
	if n.DedupeKey != "" {
		var existing string
		qerr := r.pool.QueryRow(ctx, `SELECT id FROM message_notices
			WHERE recipient_type=$1 AND recipient_id=$2 AND dedupe_key=$3`,
			n.RecipientType, n.RecipientID, n.DedupeKey).Scan(&existing)
		if qerr == nil {
			return false, existing, nil
		}
		if !noRows(qerr) {
			return false, "", fmt.Errorf("message: find duplicate notice: %w", qerr)
		}
	}
	return false, "", fmt.Errorf("message: create notice conflict")
}

func (r *NoticeRepo) ListByRecipient(ctx context.Context, recipientType int16, recipientID string, offset, limit int) ([]*domain.Notice, int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM message_notices WHERE recipient_type=$1 AND recipient_id=$2`,
		recipientType, recipientID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("message: count notices: %w", err)
	}
	rows, err := r.pool.Query(ctx, `SELECT `+noticeCols+` FROM message_notices
		WHERE recipient_type=$1 AND recipient_id=$2
		ORDER BY created_at DESC, id DESC OFFSET $3 LIMIT $4`,
		recipientType, recipientID, offset, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("message: list notices: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.Notice, 0)
	for rows.Next() {
		n, err := scanNotice(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("message: scan notice: %w", err)
		}
		out = append(out, n)
	}
	return out, total, rows.Err()
}

func (r *NoticeRepo) MarkRead(ctx context.Context, recipientType int16, recipientID, id string, now time.Time, actor string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE message_notices
		SET read_at=COALESCE(read_at,$4), updated_at=$4, updated_by=$5
		WHERE id=$1 AND recipient_type=$2 AND recipient_id=$3`,
		id, recipientType, recipientID, now, actor)
	if err != nil {
		return fmt.Errorf("message: mark notice read: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNoticeNotFound
	}
	return nil
}

func (r *NoticeRepo) MarkAllRead(ctx context.Context, recipientType int16, recipientID string, now time.Time, actor string) (int64, error) {
	tag, err := r.pool.Exec(ctx, `UPDATE message_notices
		SET read_at=$3, updated_at=$3, updated_by=$4
		WHERE recipient_type=$1 AND recipient_id=$2 AND read_at IS NULL`,
		recipientType, recipientID, now, actor)
	if err != nil {
		return 0, fmt.Errorf("message: mark notices read: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (r *NoticeRepo) UnreadCount(ctx context.Context, recipientType int16, recipientID string) (int64, error) {
	var n int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM message_notices
		WHERE recipient_type=$1 AND recipient_id=$2 AND read_at IS NULL`,
		recipientType, recipientID).Scan(&n); err != nil {
		return 0, fmt.Errorf("message: unread notice count: %w", err)
	}
	return n, nil
}

// —— TodoRepo ——

const todoCols = `id, assignee_type, assignee_id, title, description, status, priority,
	due_at, ref_type, ref_id, source_module, source_id, dedupe_key, version,
	completed_at, created_by, updated_by, created_at, updated_at`

func scanTodo(row interface{ Scan(...any) error }) (*domain.Todo, error) {
	var t domain.Todo
	var dueAt, completedAt sql.NullTime
	var dedupe sql.NullString
	if err := row.Scan(&t.ID, &t.AssigneeType, &t.AssigneeID, &t.Title, &t.Description,
		&t.Status, &t.Priority, &dueAt, &t.RefType, &t.RefID, &t.SourceModule, &t.SourceID,
		&dedupe, &t.Version, &completedAt, &t.CreatedBy, &t.UpdatedBy, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, err
	}
	if dedupe.Valid {
		t.DedupeKey = dedupe.String
	}
	t.DueAt = ptrTime(dueAt)
	t.CompletedAt = ptrTime(completedAt)
	return &t, nil
}

func (r *TodoRepo) Create(ctx context.Context, t *domain.Todo) (bool, string, error) {
	var id string
	err := r.pool.QueryRow(ctx, `INSERT INTO message_todos
		(id, assignee_type, assignee_id, title, description, status, priority, due_at,
		 ref_type, ref_id, source_module, source_id, dedupe_key, version, completed_at,
		 created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		ON CONFLICT DO NOTHING RETURNING id`,
		t.ID, t.AssigneeType, t.AssigneeID, t.Title, t.Description, t.Status, t.Priority,
		timeArg(t.DueAt), t.RefType, t.RefID, t.SourceModule, t.SourceID, nullableKey(t.DedupeKey),
		t.Version, timeArg(t.CompletedAt), t.CreatedBy, t.UpdatedBy, t.CreatedAt, t.UpdatedAt).Scan(&id)
	if err == nil {
		return true, id, nil
	}
	if !noRows(err) {
		return false, "", fmt.Errorf("message: create todo: %w", err)
	}
	if t.DedupeKey != "" {
		var existing string
		qerr := r.pool.QueryRow(ctx, `SELECT id FROM message_todos
			WHERE assignee_type=$1 AND assignee_id=$2 AND dedupe_key=$3`,
			t.AssigneeType, t.AssigneeID, t.DedupeKey).Scan(&existing)
		if qerr == nil {
			return false, existing, nil
		}
		if !noRows(qerr) {
			return false, "", fmt.Errorf("message: find duplicate todo: %w", qerr)
		}
	}
	return false, "", fmt.Errorf("message: create todo conflict")
}

func (r *TodoRepo) Get(ctx context.Context, id string) (*domain.Todo, error) {
	t, err := scanTodo(r.pool.QueryRow(ctx, `SELECT `+todoCols+` FROM message_todos WHERE id=$1`, id))
	if err != nil {
		if noRows(err) {
			return nil, domain.ErrTodoNotFound
		}
		return nil, fmt.Errorf("message: get todo: %w", err)
	}
	return t, nil
}

func (r *TodoRepo) ListByAssignee(ctx context.Context, assigneeType int16, assigneeID string, status *int16, offset, limit int) ([]*domain.Todo, int64, error) {
	where := `assignee_type=$1 AND assignee_id=$2`
	args := []any{assigneeType, assigneeID}
	if status != nil {
		where += ` AND status=$3`
		args = append(args, *status)
	}
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM message_todos WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("message: count todos: %w", err)
	}
	args = append(args, offset, limit)
	query := fmt.Sprintf(`SELECT %s FROM message_todos WHERE %s
		ORDER BY created_at DESC, id DESC OFFSET $%d LIMIT $%d`, todoCols, where, len(args)-1, len(args))
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("message: list todos: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.Todo, 0)
	for rows.Next() {
		t, err := scanTodo(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("message: scan todo: %w", err)
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

func (r *TodoRepo) OpenCount(ctx context.Context, assigneeType int16, assigneeID string) (int64, error) {
	var n int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM message_todos
		WHERE assignee_type=$1 AND assignee_id=$2 AND status=$3`, assigneeType, assigneeID, domain.TodoStatusOpen).Scan(&n); err != nil {
		return 0, fmt.Errorf("message: open todo count: %w", err)
	}
	return n, nil
}

func (r *TodoRepo) UpdateStatus(ctx context.Context, t *domain.Todo, expectedVersion int, expectedStatus int16) (bool, error) {
	tag, err := r.pool.Exec(ctx, `UPDATE message_todos
		SET status=$4, version=$5, completed_at=$6, updated_by=$7, updated_at=$8
		WHERE id=$1 AND version=$2 AND status=$3`,
		t.ID, expectedVersion, expectedStatus, t.Status, t.Version, timeArg(t.CompletedAt), t.UpdatedBy, t.UpdatedAt)
	if err != nil {
		return false, fmt.Errorf("message: transition todo: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// —— ChatRepo ——

const chatMessageCols = `id, conversation_id, seq, sender_type, sender_id, client_msg_id,
	content_type, body, created_by, updated_by, created_at, updated_at`

func scanChatMessage(row interface{ Scan(...any) error }) (*domain.ChatMessage, error) {
	var m domain.ChatMessage
	if err := row.Scan(&m.ID, &m.ConversationID, &m.Seq, &m.SenderType, &m.SenderID, &m.ClientMsgID,
		&m.ContentType, &m.Body, &m.CreatedBy, &m.UpdatedBy, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, err
	}
	return &m, nil
}

type chatConversationRow struct {
	ID            string
	Kind          int16
	DirectKey     string
	LastSeq       int64
	LastMessageAt sql.NullTime
	CreatedByType int16
	CreatedByID   string
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (c chatConversationRow) toDomain() *domain.ChatConversation {
	return &domain.ChatConversation{
		ID: c.ID, Kind: c.Kind, DirectKey: c.DirectKey, LastSeq: c.LastSeq,
		LastMessageAt: ptrTime(c.LastMessageAt), CreatedByType: c.CreatedByType,
		CreatedByID: c.CreatedByID, CreatedBy: c.CreatedBy, UpdatedBy: c.UpdatedBy,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

func scanChatConversation(row interface{ Scan(...any) error }) (*domain.ChatConversation, error) {
	var c chatConversationRow
	if err := row.Scan(&c.ID, &c.Kind, &c.DirectKey, &c.LastSeq, &c.LastMessageAt,
		&c.CreatedByType, &c.CreatedByID, &c.CreatedBy, &c.UpdatedBy,
		&c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	return c.toDomain(), nil
}

const conversationCols = `id, kind, direct_key, last_seq, last_message_at,
	created_by_type, created_by_id, created_by, updated_by, created_at, updated_at`

func (r *ChatRepo) EnsureDirect(ctx context.Context, conv *domain.ChatConversation, members []*domain.ChatMember) (*domain.ChatConversation, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("message: begin ensure direct: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var saved *domain.ChatConversation
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO message_chat_conversations
		(id, kind, direct_key, last_seq, created_by_type, created_by_id, created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,0,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (direct_key) DO NOTHING RETURNING id`,
		conv.ID, conv.Kind, conv.DirectKey, conv.CreatedByType, conv.CreatedByID,
		conv.CreatedBy, conv.UpdatedBy, conv.CreatedAt, conv.UpdatedAt).Scan(&id)
	switch {
	case err == nil:
		saved = conv
	case noRows(err):
		existing, qerr := scanChatConversation(tx.QueryRow(ctx,
			`SELECT `+conversationCols+` FROM message_chat_conversations WHERE direct_key=$1`, conv.DirectKey))
		if qerr != nil {
			if noRows(qerr) {
				return nil, fmt.Errorf("message: ensure direct: existing conversation missing")
			}
			return nil, fmt.Errorf("message: get direct conversation: %w", qerr)
		}
		saved = existing
	default:
		return nil, fmt.Errorf("message: create direct conversation: %w", err)
	}
	for _, m := range members {
		if _, err := tx.Exec(ctx, `INSERT INTO message_chat_members
			(id, conversation_id, member_type, member_id, last_read_seq, joined_at, created_by, updated_by, created_at, updated_at)
			VALUES ($1,$2,$3,$4,0,$5,$6,$7,$8,$9)
			ON CONFLICT (conversation_id, member_type, member_id) DO NOTHING`,
			m.ID, saved.ID, m.MemberType, m.MemberID, m.JoinedAt, m.CreatedBy, m.UpdatedBy, m.CreatedAt, m.UpdatedAt); err != nil {
			return nil, fmt.Errorf("message: add direct member: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("message: commit ensure direct: %w", err)
	}
	return saved, nil
}

func (r *ChatRepo) GetMember(ctx context.Context, conversationID string, memberType int16, memberID string) (*domain.ChatMember, error) {
	var m domain.ChatMember
	err := r.pool.QueryRow(ctx, `SELECT id, conversation_id, member_type, member_id, last_read_seq,
		joined_at, created_by, updated_by, created_at, updated_at
		FROM message_chat_members WHERE conversation_id=$1 AND member_type=$2 AND member_id=$3`,
		conversationID, memberType, memberID).Scan(&m.ID, &m.ConversationID, &m.MemberType, &m.MemberID,
		&m.LastReadSeq, &m.JoinedAt, &m.CreatedBy, &m.UpdatedBy, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if noRows(err) {
			return nil, domain.ErrConversationNotFound
		}
		return nil, fmt.Errorf("message: get chat member: %w", err)
	}
	return &m, nil
}

func (r *ChatRepo) ListMembers(ctx context.Context, conversationID string) ([]*domain.ChatMember, error) {
	rows, err := r.pool.Query(ctx, `SELECT id, conversation_id, member_type, member_id, last_read_seq,
		joined_at, created_by, updated_by, created_at, updated_at
		FROM message_chat_members WHERE conversation_id=$1
		ORDER BY member_type ASC, member_id ASC`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("message: list chat members: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.ChatMember, 0, 2)
	for rows.Next() {
		var m domain.ChatMember
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.MemberType, &m.MemberID, &m.LastReadSeq,
			&m.JoinedAt, &m.CreatedBy, &m.UpdatedBy, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, fmt.Errorf("message: scan chat member: %w", err)
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

func (r *ChatRepo) ListConversations(ctx context.Context, memberType int16, memberID string, offset, limit int) ([]*domain.ConversationView, int64, error) {
	var total int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM message_chat_members WHERE member_type=$1 AND member_id=$2`,
		memberType, memberID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("message: count conversations: %w", err)
	}
	rows, err := r.pool.Query(ctx, `SELECT c.id, c.kind, c.direct_key, c.last_seq, c.last_message_at,
			c.created_by_type, c.created_by_id, c.created_by, c.updated_by, c.created_at, c.updated_at,
			m2.member_type, m2.member_id,
			lm.id, lm.seq, lm.sender_type, lm.sender_id, lm.client_msg_id, lm.content_type, lm.body,
			lm.created_by, lm.updated_by, lm.created_at, lm.updated_at,
			(SELECT count(*) FROM message_chat_messages um
			  WHERE um.conversation_id=c.id AND um.seq > m.last_read_seq
			    AND NOT (um.sender_type=m.member_type AND um.sender_id=m.member_id)) AS unread
		FROM message_chat_members m
		JOIN message_chat_conversations c ON c.id=m.conversation_id
		JOIN message_chat_members m2 ON m2.conversation_id=c.id
			AND NOT (m2.member_type=m.member_type AND m2.member_id=m.member_id)
		LEFT JOIN message_chat_messages lm ON lm.conversation_id=c.id AND lm.seq=c.last_seq
		WHERE m.member_type=$1 AND m.member_id=$2
		ORDER BY COALESCE(c.last_message_at, c.created_at) DESC, c.id DESC
		OFFSET $3 LIMIT $4`, memberType, memberID, offset, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("message: list conversations: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.ConversationView, 0)
	for rows.Next() {
		var c chatConversationRow
		var peerType int16
		var peerID string
		var lmID, lmSenderID, lmClientMsgID, lmBody, lmCreatedBy, lmUpdatedBy sql.NullString
		var lmSeq, lmSenderType, lmContentType sql.NullInt64
		var lmCreatedAt, lmUpdatedAt sql.NullTime
		var unread int64
		if err := rows.Scan(&c.ID, &c.Kind, &c.DirectKey, &c.LastSeq, &c.LastMessageAt,
			&c.CreatedByType, &c.CreatedByID, &c.CreatedBy, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt,
			&peerType, &peerID,
			&lmID, &lmSeq, &lmSenderType, &lmSenderID, &lmClientMsgID, &lmContentType, &lmBody,
			&lmCreatedBy, &lmUpdatedBy, &lmCreatedAt, &lmUpdatedAt, &unread); err != nil {
			return nil, 0, fmt.Errorf("message: scan conversation: %w", err)
		}
		view := &domain.ConversationView{Conversation: c.toDomain(), PeerType: peerType, PeerID: peerID, Unread: unread}
		if lmID.Valid {
			view.LastMessage = &domain.ChatMessage{
				ID: lmID.String, ConversationID: c.ID, Seq: lmSeq.Int64,
				SenderType: int16(lmSenderType.Int64), SenderID: lmSenderID.String,
				ClientMsgID: lmClientMsgID.String, ContentType: int16(lmContentType.Int64),
				Body: lmBody.String, CreatedBy: lmCreatedBy.String, UpdatedBy: lmUpdatedBy.String,
				CreatedAt: lmCreatedAt.Time, UpdatedAt: lmUpdatedAt.Time,
			}
		}
		out = append(out, view)
	}
	return out, total, rows.Err()
}

// ListMessages 会话消息（seq 倒序游标翻页：beforeSeq=0 取最新页，>0 取
// seq<beforeSeq 的更早页；多取 1 行判定 hasMore——不做 count(*) 全表计数，
// 大历史 O(limit) 翻页；审计 #26）。
func (r *ChatRepo) ListMessages(ctx context.Context, conversationID string, beforeSeq int64, limit int) ([]*domain.ChatMessage, bool, error) {
	if limit <= 0 {
		limit = 1
	}
	rows, err := r.pool.Query(ctx, `SELECT `+chatMessageCols+` FROM message_chat_messages
		WHERE conversation_id=$1 AND ($2 = 0 OR seq < $2) ORDER BY seq DESC LIMIT $3`,
		conversationID, beforeSeq, limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("message: list chat messages: %w", err)
	}
	defer rows.Close()
	out := make([]*domain.ChatMessage, 0, limit)
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return nil, false, fmt.Errorf("message: scan chat message: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	return out, hasMore, nil
}

func (r *ChatRepo) SendMessage(ctx context.Context, msg *domain.ChatMessage, now time.Time) (*domain.ChatMessage, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("message: begin send chat: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var convID string
	if err := tx.QueryRow(ctx, `SELECT id FROM message_chat_conversations WHERE id=$1 FOR UPDATE`,
		msg.ConversationID).Scan(&convID); err != nil {
		if noRows(err) {
			return nil, false, domain.ErrConversationNotFound
		}
		return nil, false, fmt.Errorf("message: lock conversation: %w", err)
	}
	var member bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM message_chat_members
		WHERE conversation_id=$1 AND member_type=$2 AND member_id=$3)`,
		msg.ConversationID, msg.SenderType, msg.SenderID).Scan(&member); err != nil {
		return nil, false, fmt.Errorf("message: check chat member: %w", err)
	}
	if !member {
		return nil, false, domain.ErrConversationNotFound
	}
	existing, err := scanChatMessage(tx.QueryRow(ctx, `SELECT `+chatMessageCols+` FROM message_chat_messages
		WHERE conversation_id=$1 AND sender_type=$2 AND sender_id=$3 AND client_msg_id=$4`,
		msg.ConversationID, msg.SenderType, msg.SenderID, msg.ClientMsgID))
	if err == nil {
		return existing, false, nil
	}
	if !noRows(err) {
		return nil, false, fmt.Errorf("message: find idempotent chat message: %w", err)
	}
	var seq int64
	if err := tx.QueryRow(ctx, `UPDATE message_chat_conversations
		SET last_seq=last_seq+1, last_message_at=$2, updated_at=$2, updated_by=$3
		WHERE id=$1 RETURNING last_seq`, msg.ConversationID, now, msg.SenderID).Scan(&seq); err != nil {
		return nil, false, fmt.Errorf("message: allocate chat seq: %w", err)
	}
	msg.Seq = seq
	var savedID string
	if err := tx.QueryRow(ctx, `INSERT INTO message_chat_messages
		(id, conversation_id, seq, sender_type, sender_id, client_msg_id, content_type, body,
		 created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		msg.ID, msg.ConversationID, msg.Seq, msg.SenderType, msg.SenderID, msg.ClientMsgID,
		msg.ContentType, msg.Body, msg.CreatedBy, msg.UpdatedBy, msg.CreatedAt, msg.UpdatedAt).Scan(&savedID); err != nil {
		if database.IsUniqueViolation(err) {
			return nil, false, fmt.Errorf("message: chat message unique conflict")
		}
		return nil, false, fmt.Errorf("message: insert chat message: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("message: commit chat message: %w", err)
	}
	return msg, true, nil
}

func (r *ChatRepo) MarkRead(ctx context.Context, conversationID string, memberType int16, memberID string, seq int64, now time.Time, actor string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE message_chat_members m
		SET last_read_seq=GREATEST(m.last_read_seq, LEAST($4, c.last_seq)),
		    updated_at=$5, updated_by=$6
		FROM message_chat_conversations c
		WHERE m.conversation_id=$1 AND m.member_type=$2 AND m.member_id=$3 AND c.id=m.conversation_id`,
		conversationID, memberType, memberID, seq, now, actor)
	if err != nil {
		return fmt.Errorf("message: mark chat read: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrConversationNotFound
	}
	return nil
}

func (r *ChatRepo) UnreadCount(ctx context.Context, memberType int16, memberID string) (int64, error) {
	var n int64
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM message_chat_members m
		JOIN message_chat_messages msg ON msg.conversation_id=m.conversation_id
		WHERE m.member_type=$1 AND m.member_id=$2 AND msg.seq > m.last_read_seq
		  AND NOT (msg.sender_type=m.member_type AND msg.sender_id=m.member_id)`,
		memberType, memberID).Scan(&n); err != nil {
		return 0, fmt.Errorf("message: unread chat count: %w", err)
	}
	return n, nil
}

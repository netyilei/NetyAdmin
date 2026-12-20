// chat.go：1:1 聊天子域（管理员↔管理员、管理员↔用户；会话/消息/已读/幂等）。
package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	messageapi "github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/api/ws"
	"github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// ChatRepo 是聊天持久化契约（adapters 实现；事务/行锁/唯一约束在适配器内）。
type ChatRepo interface {
	EnsureDirect(ctx context.Context, conv *domain.ChatConversation, members []*domain.ChatMember) (*domain.ChatConversation, error)
	GetMember(ctx context.Context, conversationID string, memberType int16, memberID string) (*domain.ChatMember, error)
	ListMembers(ctx context.Context, conversationID string) ([]*domain.ChatMember, error)
	ListConversations(ctx context.Context, memberType int16, memberID string, offset, limit int) ([]*domain.ConversationView, int64, error)
	// ListMessages 会话消息（seq 倒序；beforeSeq=0 取最新页，>0 取 seq<beforeSeq
	// 的更早页；返回 hasMore=是否还有更早消息）。
	ListMessages(ctx context.Context, conversationID string, beforeSeq int64, limit int) ([]*domain.ChatMessage, bool, error)
	SendMessage(ctx context.Context, msg *domain.ChatMessage, now time.Time) (*domain.ChatMessage, bool, error)
	MarkRead(ctx context.Context, conversationID string, memberType int16, memberID string, seq int64, now time.Time, actor string) error
	UnreadCount(ctx context.Context, memberType int16, memberID string) (int64, error)
}

// ConversationSummary 是会话列表投影（含对端资料与未读数）。
type ConversationSummary struct {
	Conversation *domain.ChatConversation
	Peer         messageapi.PrincipalProfile
	LastMessage  *domain.ChatMessage
	Unread       int64
}

// ChatService 是聊天应用服务。
type ChatService struct {
	base      centerBase
	repo      ChatRepo
	directory messageapi.PrincipalDirectory
}

func NewChatService(log *slog.Logger) *ChatService {
	return &ChatService{base: newCenterBase(log)}
}

func (s *ChatService) AttachRepo(repo ChatRepo)                     { s.repo = repo }
func (s *ChatService) SetPublisher(p Publisher)                     { s.base.setPublisher(p) }
func (s *ChatService) SetDirectory(d messageapi.PrincipalDirectory) { s.directory = d }

func (s *ChatService) ready() error {
	if s.repo == nil {
		return domain.ErrNotReady
	}
	return nil
}

func (s *ChatService) lookup(ctx context.Context, typ int16, id string) (messageapi.PrincipalProfile, error) {
	if s.directory == nil {
		return messageapi.PrincipalProfile{}, domain.ErrDirectoryUnavailable
	}
	p, err := s.directory.Lookup(ctx, domain.RecipientTypeName(typ), id)
	if err != nil {
		if errors.Is(err, messageapi.ErrPrincipalNotFound) {
			return messageapi.PrincipalProfile{}, domain.ErrPrincipalNotFound
		}
		return messageapi.PrincipalProfile{}, err
	}
	if p.Disabled {
		// 禁用账号不得参与新会话建立（审计 #27）。
		return messageapi.PrincipalProfile{}, domain.ErrPrincipalDisabled
	}
	if p.Type == "" {
		p.Type = domain.RecipientTypeName(typ)
	}
	if p.ID == "" {
		p.ID = id
	}
	return p, nil
}

// EnsureDirect 确保直接会话存在（canonical direct_key 唯一）；返回会话 ID。
func (s *ChatService) EnsureDirect(ctx context.Context, in messageapi.EnsureDirectInput) (string, error) {
	if err := s.ready(); err != nil {
		return "", err
	}
	at, ok := domain.ParseRecipientType(in.ActorType)
	if !ok {
		return "", fmt.Errorf("%w: actor_type", domain.ErrChatInvalid)
	}
	pt, ok := domain.ParseRecipientType(in.PeerType)
	if !ok {
		return "", fmt.Errorf("%w: peer_type", domain.ErrChatInvalid)
	}
	actorID, ok := domain.NormalizeRequired(in.ActorID, 128)
	if !ok {
		return "", fmt.Errorf("%w: actor_id", domain.ErrChatInvalid)
	}
	peerID, ok := domain.NormalizeRequired(in.PeerID, 128)
	if !ok {
		return "", fmt.Errorf("%w: peer_id", domain.ErrChatInvalid)
	}
	if at == pt && actorID == peerID {
		return "", domain.ErrChatSelf
	}
	if at == domain.RecipientUser && pt == domain.RecipientUser {
		return "", fmt.Errorf("%w: user-to-user chat is not supported", domain.ErrChatInvalid)
	}
	if _, err := s.lookup(ctx, at, actorID); err != nil {
		return "", err
	}
	if _, err := s.lookup(ctx, pt, peerID); err != nil {
		return "", err
	}
	now := s.base.now().UTC()
	conv := &domain.ChatConversation{
		ID: s.base.ulid(), Kind: domain.ChatKindDirect,
		DirectKey:     domain.DirectKey(at, actorID, pt, peerID),
		CreatedByType: at, CreatedByID: actorID, CreatedBy: actorID, UpdatedBy: actorID,
		CreatedAt: now, UpdatedAt: now,
	}
	members := []*domain.ChatMember{
		{ID: s.base.ulid(), ConversationID: conv.ID, MemberType: at, MemberID: actorID, JoinedAt: now, CreatedBy: actorID, UpdatedBy: actorID, CreatedAt: now, UpdatedAt: now},
		{ID: s.base.ulid(), ConversationID: conv.ID, MemberType: pt, MemberID: peerID, JoinedAt: now, CreatedBy: actorID, UpdatedBy: actorID, CreatedAt: now, UpdatedAt: now},
	}
	saved, err := s.repo.EnsureDirect(ctx, conv, members)
	if err != nil {
		return "", err
	}
	if saved == nil || saved.ID == "" {
		return conv.ID, nil
	}
	return saved.ID, nil
}

// SendMessage 发送消息（client_msg_id 幂等；会话内 seq 由仓储事务分配）。
func (s *ChatService) SendMessage(ctx context.Context, in messageapi.SendMessageInput) (messageapi.ChatMessage, error) {
	if err := s.ready(); err != nil {
		return messageapi.ChatMessage{}, err
	}
	convID, ok := domain.NormalizeRequired(in.ConversationID, 128)
	if !ok {
		return messageapi.ChatMessage{}, fmt.Errorf("%w: conversation_id", domain.ErrChatInvalid)
	}
	senderType, ok := domain.ParseRecipientType(in.SenderType)
	if !ok {
		return messageapi.ChatMessage{}, fmt.Errorf("%w: sender_type", domain.ErrChatInvalid)
	}
	senderID, ok := domain.NormalizeRequired(in.SenderID, 128)
	if !ok {
		return messageapi.ChatMessage{}, fmt.Errorf("%w: sender_id", domain.ErrChatInvalid)
	}
	clientMsgID, ok := domain.NormalizeClientMsgID(in.ClientMsgID)
	if !ok {
		return messageapi.ChatMessage{}, fmt.Errorf("%w: client_msg_id", domain.ErrChatInvalid)
	}
	contentType := domain.ChatContentText
	if in.ContentType != "" {
		ct, ok := domain.ParseChatContentType(in.ContentType)
		if !ok {
			return messageapi.ChatMessage{}, fmt.Errorf("%w: content_type", domain.ErrChatInvalid)
		}
		contentType = ct
	}
	body, ok := domain.NormalizeRequired(in.Body, domain.ChatContentMaxLen)
	if !ok {
		return messageapi.ChatMessage{}, fmt.Errorf("%w: body", domain.ErrChatInvalid)
	}
	now := s.base.now().UTC()
	msg := &domain.ChatMessage{
		ID: s.base.ulid(), ConversationID: convID, SenderType: senderType, SenderID: senderID,
		ClientMsgID: clientMsgID, ContentType: contentType, Body: body,
		CreatedBy: senderID, UpdatedBy: senderID, CreatedAt: now, UpdatedAt: now,
	}
	saved, created, err := s.repo.SendMessage(ctx, msg, now)
	if err != nil {
		return messageapi.ChatMessage{}, err
	}
	if created && saved != nil {
		members, merr := s.repo.ListMembers(ctx, saved.ConversationID)
		if merr != nil {
			if s.base.log != nil {
				s.base.log.Warn("message: chat list members for push failed", "conversation", saved.ConversationID, "err", merr)
			}
		} else {
			data := ws.ChatMessageData{
				ConversationID: saved.ConversationID, Seq: saved.Seq,
				Sender:      ws.ChatSender{Type: domain.RecipientTypeName(saved.SenderType), ID: saved.SenderID},
				ContentType: domain.ChatContentTypeName(saved.ContentType), Body: saved.Body,
				ClientMsgID: saved.ClientMsgID, CreatedAt: saved.CreatedAt,
			}
			ref := &messageapi.Ref{Type: "message.chat.conversation", ID: saved.ConversationID}
			for _, m := range members {
				s.base.publishBusiness(ctx, recipientChannel(m.MemberType, m.MemberID), ws.KindChatMessageCreated, saved.ID, data, ref)
			}
		}
	}
	return toAPIChatMessage(saved), nil
}

func toAPIChatMessage(m *domain.ChatMessage) messageapi.ChatMessage {
	if m == nil {
		return messageapi.ChatMessage{}
	}
	return messageapi.ChatMessage{
		ID: m.ID, ConversationID: m.ConversationID, Seq: m.Seq,
		SenderType: domain.RecipientTypeName(m.SenderType), SenderID: m.SenderID,
		ClientMsgID: m.ClientMsgID, ContentType: domain.ChatContentTypeName(m.ContentType),
		Body: m.Body, CreatedAt: m.CreatedAt,
	}
}

// ListConversations 会话列表（对端资料 best-effort 补全，不回联跨模块表）。
func (s *ChatService) ListConversations(ctx context.Context, principalType, principalID string, offset, limit int) ([]*ConversationSummary, int64, error) {
	if err := s.ready(); err != nil {
		return nil, 0, err
	}
	mt, ok := domain.ParseRecipientType(principalType)
	if !ok {
		return nil, 0, fmt.Errorf("%w: principal_type", domain.ErrChatInvalid)
	}
	pid, ok := domain.NormalizeRequired(principalID, 128)
	if !ok {
		return nil, 0, fmt.Errorf("%w: principal_id", domain.ErrChatInvalid)
	}
	views, total, err := s.repo.ListConversations(ctx, mt, pid, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	// 目录批量查询：对端按类型分组一次取资料（消除逐会话 N+1 Lookup；审计 #27）。
	peerProfiles := map[string]map[string]messageapi.PrincipalProfile{}
	if s.directory != nil && len(views) > 0 {
		idsByType := map[string][]string{}
		for _, v := range views {
			t := domain.RecipientTypeName(v.PeerType)
			idsByType[t] = append(idsByType[t], v.PeerID)
		}
		for t, ids := range idsByType {
			if m, merr := s.directory.LookupMany(ctx, t, ids); merr == nil {
				peerProfiles[t] = m
			}
		}
	}
	out := make([]*ConversationSummary, 0, len(views))
	for _, v := range views {
		summary := &ConversationSummary{Conversation: v.Conversation, LastMessage: v.LastMessage, Unread: v.Unread}
		peerType := domain.RecipientTypeName(v.PeerType)
		summary.Peer = messageapi.PrincipalProfile{Type: peerType, ID: v.PeerID}
		if m := peerProfiles[peerType]; m != nil {
			if p, ok := m[v.PeerID]; ok {
				if p.Type == "" {
					p.Type = peerType
				}
				if p.ID == "" {
					p.ID = v.PeerID
				}
				summary.Peer = p
			}
		}
		out = append(out, summary)
	}
	return out, total, nil
}

// ListMessages 会话消息（seq 倒序游标翻页：beforeSeq=0 取最新一页，>0 取
// seq<beforeSeq 的更早一页；返回 hasMore=是否还有更早消息；成员校验）。
func (s *ChatService) ListMessages(ctx context.Context, principalType, principalID, conversationID string, beforeSeq int64, limit int) ([]*domain.ChatMessage, bool, error) {
	if err := s.ready(); err != nil {
		return nil, false, err
	}
	mt, ok := domain.ParseRecipientType(principalType)
	if !ok {
		return nil, false, fmt.Errorf("%w: principal_type", domain.ErrChatInvalid)
	}
	pid, ok := domain.NormalizeRequired(principalID, 128)
	if !ok {
		return nil, false, fmt.Errorf("%w: principal_id", domain.ErrChatInvalid)
	}
	convID, ok := domain.NormalizeRequired(conversationID, 128)
	if !ok {
		return nil, false, fmt.Errorf("%w: conversation_id", domain.ErrChatInvalid)
	}
	if beforeSeq < 0 {
		return nil, false, fmt.Errorf("%w: before_seq", domain.ErrChatInvalid)
	}
	if _, err := s.repo.GetMember(ctx, convID, mt, pid); err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	return s.repo.ListMessages(ctx, convID, beforeSeq, limit)
}

// MarkRead 推进成员已读游标（单调不倒退）。
func (s *ChatService) MarkRead(ctx context.Context, principalType, principalID, conversationID string, seq int64, actor string) error {
	if err := s.ready(); err != nil {
		return err
	}
	mt, ok := domain.ParseRecipientType(principalType)
	if !ok {
		return fmt.Errorf("%w: principal_type", domain.ErrChatInvalid)
	}
	pid, ok := domain.NormalizeRequired(principalID, 128)
	if !ok {
		return fmt.Errorf("%w: principal_id", domain.ErrChatInvalid)
	}
	convID, ok := domain.NormalizeRequired(conversationID, 128)
	if !ok {
		return fmt.Errorf("%w: conversation_id", domain.ErrChatInvalid)
	}
	if seq < 0 {
		return fmt.Errorf("%w: last_read_seq", domain.ErrChatInvalid)
	}
	if actor == "" {
		actor = pid
	}
	return s.repo.MarkRead(ctx, convID, mt, pid, seq, s.base.now().UTC(), actor)
}

func (s *ChatService) UnreadCount(ctx context.Context, principalType, principalID string) (int64, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	mt, ok := domain.ParseRecipientType(principalType)
	if !ok {
		return 0, fmt.Errorf("%w: principal_type", domain.ErrChatInvalid)
	}
	pid, ok := domain.NormalizeRequired(principalID, 128)
	if !ok {
		return 0, fmt.Errorf("%w: principal_id", domain.ErrChatInvalid)
	}
	return s.repo.UnreadCount(ctx, mt, pid)
}

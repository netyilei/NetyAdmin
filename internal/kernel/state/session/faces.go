// faces.go：三个面的操作——吊销检查/标记、会话存取、刷新轮换（一次性）。
// 语义由 Backend 实现承载（Redis 后端见 redis_backend.go；single 无 Redis
// 的 DB 后端见 identity/adapters/session_db.go）。
package session

import (
	"context"
	"errors"
	"time"
)

func (s *Store) backendOrErr() (Backend, error) {
	if s == nil || s.backend == nil {
		return nil, errors.New("session: backend not configured")
	}
	return s.backend, nil
}

// Revoke 吊销 token 的 jti（TTL = token 剩余寿命；过期自动滚出；幂等）。
func (s *Store) Revoke(ctx context.Context, jti string, ttl time.Duration) error {
	b, err := s.backendOrErr()
	if err != nil {
		return err
	}
	return b.Revoke(ctx, jti, ttl)
}

// IsRevoked 检查 jti 是否已吊销（Redis 失败 → single 有 DB 回调则回退、multi fail-closed）。
func (s *Store) IsRevoked(ctx context.Context, jti string) (bool, error) {
	b, err := s.backendOrErr()
	if err != nil {
		return false, err
	}
	return b.IsRevoked(ctx, jti)
}

// SessionRevocationKey 是会话级吊销键（带前缀与 jti 吊销区分；
// identity Logout 同时按 jti 与 sid 吊销，确保同会话历史 access 全部失效）。
// sessionRevocationKeyPrefix 是会话级吊销键命名空间段（与 jti 吊销键区分；
// 键形如 <root>:<env>:sess:revoked:sid:<sessionID>）。
const sessionRevocationKeyPrefix = "sid:"

func SessionRevocationKey(sessionID string) string { return sessionRevocationKeyPrefix + sessionID }

// RevokeSession 吊销整条会话链（sid）；TTL 覆盖该会话 access token 剩余寿命。
func (s *Store) RevokeSession(ctx context.Context, sessionID string, ttl time.Duration) error {
	return s.Revoke(ctx, SessionRevocationKey(sessionID), ttl)
}

// pairRevocationBackend 是后端可选的 jti+sid 单次查询面（Redis Lua / DB 单查询）。
type pairRevocationBackend interface {
	IsRevokedPair(ctx context.Context, jti, sid string) (bool, error)
}

// IsRevokedPair 一次检查 jti 与会话链 sid（后端未实现时退回两次 IsRevoked，
// 语义等价；供认证器可选快速路径消费）。
func (s *Store) IsRevokedPair(ctx context.Context, jti, sid string) (bool, error) {
	b, err := s.backendOrErr()
	if err != nil {
		return false, err
	}
	if pb, ok := b.(pairRevocationBackend); ok {
		return pb.IsRevokedPair(ctx, jti, sid)
	}
	revoked, err := b.IsRevoked(ctx, jti)
	if err != nil || revoked {
		return revoked, err
	}
	return b.IsRevoked(ctx, SessionRevocationKey(sid))
}

// IsSessionRevoked 检查会话链是否已吊销。
func (s *Store) IsSessionRevoked(ctx context.Context, sessionID string) (bool, error) {
	return s.IsRevoked(ctx, SessionRevocationKey(sessionID))
}

// PutSession 存会话负载（登录/轮换时写）。
func (s *Store) PutSession(ctx context.Context, sessionID string, payload []byte, ttl time.Duration) error {
	b, err := s.backendOrErr()
	if err != nil {
		return err
	}
	return b.PutSession(ctx, sessionID, payload, ttl)
}

// GetSession 读会话负载（Redis → 未命中/不可用按策略走 DB 回退）。
func (s *Store) GetSession(ctx context.Context, sessionID string) ([]byte, bool, error) {
	b, err := s.backendOrErr()
	if err != nil {
		return nil, false, err
	}
	return b.GetSession(ctx, sessionID)
}

// DropSession 删除会话（登出/吊销联动）。
func (s *Store) DropSession(ctx context.Context, sessionID string) error {
	b, err := s.backendOrErr()
	if err != nil {
		return err
	}
	return b.DropSession(ctx, sessionID)
}

// RotateRefresh 刷新令牌轮换：旧 token 属于该会话 → 原子作废旧、签发位。
func (s *Store) RotateRefresh(ctx context.Context, oldToken, newToken, sessionID string, ttl time.Duration) error {
	b, err := s.backendOrErr()
	if err != nil {
		return err
	}
	return b.RotateRefresh(ctx, oldToken, newToken, sessionID, ttl)
}

// BindRefresh 登录时绑定首个 refresh token → 会话。
func (s *Store) BindRefresh(ctx context.Context, token, sessionID string, ttl time.Duration) error {
	b, err := s.backendOrErr()
	if err != nil {
		return err
	}
	return b.BindRefresh(ctx, token, sessionID, ttl)
}

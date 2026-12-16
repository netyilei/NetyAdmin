// session_db.go：single 拓扑无 Redis 启动期使用的 Session DB 后端
// （session.Backend 的 Postgres 实现；表归属 identity：admin_sessions /
// admin_token_revocations / admin_refresh_tokens）。
package adapters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/state/session"
)

// SessionDBBackend 实现 session.Backend，使用 Postgres 持久化会话/吊销/refresh。
type SessionDBBackend struct {
	pool *database.Pool
}

// NewSessionDBBackend 创建 DB 会话后端（仅 single 拓扑启动期无 Redis 时装配）。
func NewSessionDBBackend(pool *database.Pool) *SessionDBBackend {
	return &SessionDBBackend{pool: pool}
}

// DirectDB 标记该后端已直接落 DB（identity 跳过重复 read-fallback 写）。
func (b *SessionDBBackend) DirectDB() bool { return true }

func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Revoke 写入吊销记录（幂等；过期时间取更长者，防重放覆盖短 TTL）。
func (b *SessionDBBackend) Revoke(ctx context.Context, jti string, ttl time.Duration) error {
	if _, err := b.pool.Exec(ctx, `
		INSERT INTO admin_token_revocations (jti, expires_at)
		VALUES ($1, now() + ($2::double precision * interval '1 second'))
		ON CONFLICT (jti) DO UPDATE SET expires_at = GREATEST(admin_token_revocations.expires_at, EXCLUDED.expires_at)`,
		jti, ttl.Seconds()); err != nil {
		return fmt.Errorf("session: db revoke %s: %w", jti, err)
	}
	return nil
}

// IsRevoked 查询吊销（过期记录视为未吊销，避免依赖清理任务及时性）。
func (b *SessionDBBackend) IsRevoked(ctx context.Context, jti string) (bool, error) {
	var revoked bool
	if err := b.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM admin_token_revocations WHERE jti = $1 AND expires_at > now())`,
		jti).Scan(&revoked); err != nil {
		return false, fmt.Errorf("session: db is_revoked %s: %w", jti, err)
	}
	return revoked, nil
}

// IsRevokedPair 单查询同时检查 jti 与会话链吊销（语义同两次 IsRevoked）。
func (b *SessionDBBackend) IsRevokedPair(ctx context.Context, jti, sid string) (bool, error) {
	var revoked bool
	if err := b.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM admin_token_revocations WHERE jti = $1 AND expires_at > now())
		    OR EXISTS (SELECT 1 FROM admin_token_revocations WHERE jti = $2 AND expires_at > now())`,
		jti, session.SessionRevocationKey(sid)).Scan(&revoked); err != nil {
		return false, fmt.Errorf("session: db is_revoked_pair %s/%s: %w", jti, sid, err)
	}
	return revoked, nil
}

// PutSession 写会话（admin_id 从 session payload JSON 提取，保持表约束完整）。
func (b *SessionDBBackend) PutSession(ctx context.Context, sessionID string, payload []byte, ttl time.Duration) error {
	var meta struct {
		AdminID string `json:"admin_id"`
	}
	if err := json.Unmarshal(payload, &meta); err != nil {
		return fmt.Errorf("session: db put session payload decode: %w", err)
	}
	if meta.AdminID == "" {
		return errors.New("session: db put session missing admin_id in payload")
	}
	if _, err := b.pool.Exec(ctx, `
		INSERT INTO admin_sessions (session_id, admin_id, payload, expires_at)
		VALUES ($1, $2, $3, now() + ($4::double precision * interval '1 second'))
		ON CONFLICT (session_id) DO UPDATE SET
			admin_id = EXCLUDED.admin_id,
			payload = EXCLUDED.payload,
			expires_at = EXCLUDED.expires_at`,
		sessionID, meta.AdminID, payload, ttl.Seconds()); err != nil {
		return fmt.Errorf("session: db put session %s: %w", sessionID, err)
	}
	return nil
}

// GetSession 读会话（过期视为未命中）。
func (b *SessionDBBackend) GetSession(ctx context.Context, sessionID string) ([]byte, bool, error) {
	var payload []byte
	err := b.pool.QueryRow(ctx, `
		SELECT payload FROM admin_sessions WHERE session_id = $1 AND expires_at > now()`,
		sessionID).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("session: db get session %s: %w", sessionID, err)
	}
	return payload, true, nil
}

// DropSession 删除会话（FK 级联清理该会话 refresh token 行）。
func (b *SessionDBBackend) DropSession(ctx context.Context, sessionID string) error {
	if _, err := b.pool.Exec(ctx, `DELETE FROM admin_sessions WHERE session_id = $1`, sessionID); err != nil {
		return fmt.Errorf("session: db drop session %s: %w", sessionID, err)
	}
	return nil
}

// BindRefresh 绑定 refresh token 哈希 → 会话（token 冲突返回 session.ErrDenied）。
func (b *SessionDBBackend) BindRefresh(ctx context.Context, token, sessionID string, ttl time.Duration) error {
	tag, err := b.pool.Exec(ctx, `
		INSERT INTO admin_refresh_tokens (token_hash, session_id, expires_at)
		VALUES ($1, $2, now() + ($3::double precision * interval '1 second')) ON CONFLICT (token_hash) DO NOTHING`,
		hashRefreshToken(token), sessionID, ttl.Seconds())
	if err != nil {
		return fmt.Errorf("session: db bind refresh: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return session.ErrDenied
	}
	return nil
}

// RotateRefresh 单事务原子轮换：旧 token 必须属于该会话且未过期 → 删旧插新。
func (b *SessionDBBackend) RotateRefresh(ctx context.Context, oldToken, newToken, sessionID string, ttl time.Duration) error {
	return database.WithinTx(ctx, b.pool, func(ctx context.Context) error {
		tx := database.TxFrom(ctx)
		tag, err := tx.Exec(ctx, `
			DELETE FROM admin_refresh_tokens
			WHERE token_hash = $1 AND session_id = $2 AND expires_at > now()`,
			hashRefreshToken(oldToken), sessionID)
		if err != nil {
			return fmt.Errorf("session: db rotate consume: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return session.ErrDenied
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO admin_refresh_tokens (token_hash, session_id, expires_at)
			VALUES ($1, $2, now() + ($3::double precision * interval '1 second'))`,
			hashRefreshToken(newToken), sessionID, ttl.Seconds()); err != nil {
			return fmt.Errorf("session: db rotate bind: %w", err)
		}
		return nil
	})
}

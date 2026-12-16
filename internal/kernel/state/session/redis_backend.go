// redis_backend.go：Session Backend 的 Redis 实现（原 faces.go 语义收拢）。
package session

import (
	"context"
	"fmt"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/observability"
)

// redisBackend 持有 Redis 客户端与 DB 读回退回调/降级策略。
type redisBackend struct {
	client        Client
	topo          Topology
	revDB         RevocationFallback
	sessionDB     SessionFallback
	metrics       *observability.Metrics
	prefixRevoked string
	prefixStore   string
	prefixRefresh string
}

func newRedisBackend(client Client, topo Topology, ns string, revDB RevocationFallback, sessionDB SessionFallback, metrics *observability.Metrics) *redisBackend {
	return &redisBackend{
		client: client, topo: topo, revDB: revDB, sessionDB: sessionDB, metrics: metrics,
		prefixRevoked: ns + ":revoked:",
		prefixStore:   ns + ":store:",
		prefixRefresh: ns + ":refresh:",
	}
}

func (b *redisBackend) dbFallbackAllowed(face string) bool {
	p := PolicyFor(face)
	if b.topo == TopologySingle {
		return p.OnSingle == DBFallbackOrFail && p.HasDBFallback
	}
	return false // multi fail_closed：DB 回调不改变声明
}

// Revoke 吊销 jti（写路径无 DB 回退；Redis 不可用按错误返回，调用方决定阻断）。
func (b *redisBackend) Revoke(ctx context.Context, jti string, ttl time.Duration) error {
	if _, err := b.client.SetNX(ctx, b.prefixRevoked+jti, 1, ttl); err != nil {
		return fmt.Errorf("session: revoke %s: %w", jti, err)
	}
	return nil
}

func (b *redisBackend) IsRevoked(ctx context.Context, jti string) (bool, error) {
	revoked, err := b.client.Exists(ctx, b.prefixRevoked+jti)
	if err == nil {
		if revoked {
			return true, nil
		}
		// single + DB 回退：Redis 恢复后仍需认 DB 持久吊销（故障期间写入的
		// 吊销标记不在 Redis，直接返回 false 会让已登出 token 复活）。
		if b.topo == TopologySingle && b.revDB != nil {
			dbRevoked, dbErr := b.revDB(ctx, jti)
			if dbErr != nil {
				return false, fmt.Errorf("%w: revocation db check: %w", ErrUnavailable, dbErr)
			}
			return dbRevoked, nil
		}
		return false, nil
	}
	if b.topo == TopologySingle && b.revDB != nil {
		if b.metrics != nil {
			b.metrics.SessionDBFallbacks.WithLabelValues("revocation").Inc()
		}
		dbRevoked, dbErr := b.revDB(ctx, jti)
		if dbErr != nil {
			return false, fmt.Errorf("%w: revocation db fallback: %w", ErrUnavailable, dbErr)
		}
		return dbRevoked, nil
	}
	if b.metrics != nil {
		b.metrics.SessionFailClosed.WithLabelValues("revocation").Inc()
	}
	return false, fmt.Errorf("%w: is_revoked %s: %w", ErrUnavailable, jti, err)
}

// existsPairLua 单次往返查询 jti 与会话链吊销键（EXISTS 0/1 相加：>0 即已吊销）。
const existsPairLua = `return redis.call("EXISTS", KEYS[1]) + redis.call("EXISTS", KEYS[2])`

// IsRevokedPair 同时检查 jti 与 sid 会话链吊销（1 次 Redis RTT，语义等价于
// 两次 IsRevoked；Redis 失败时按 single DB 回退 / multi fail-closed 处理）。
func (b *redisBackend) IsRevokedPair(ctx context.Context, jti, sid string) (bool, error) {
	v, err := b.client.Eval(ctx, existsPairLua,
		[]string{b.prefixRevoked + jti, b.prefixRevoked + SessionRevocationKey(sid)})
	if err == nil {
		n, ok := v.(int64)
		if !ok {
			return false, fmt.Errorf("%w: unexpected revocation pair result %T", ErrUnavailable, v)
		}
		if n > 0 {
			return true, nil
		}
		if b.topo == TopologySingle && b.revDB != nil {
			return b.pairFromDB(ctx, jti, sid, "revocation db check")
		}
		return false, nil
	}
	if b.topo == TopologySingle && b.revDB != nil {
		if b.metrics != nil {
			b.metrics.SessionDBFallbacks.WithLabelValues("revocation").Inc()
		}
		return b.pairFromDB(ctx, jti, sid, "revocation db fallback")
	}
	if b.metrics != nil {
		b.metrics.SessionFailClosed.WithLabelValues("revocation").Inc()
	}
	return false, fmt.Errorf("%w: is_revoked_pair %s/%s: %w", ErrUnavailable, jti, sid, err)
}

func (b *redisBackend) pairFromDB(ctx context.Context, jti, sid, op string) (bool, error) {
	revoked, dbErr := b.revDB(ctx, jti)
	if dbErr != nil {
		return false, fmt.Errorf("%w: %s: %w", ErrUnavailable, op, dbErr)
	}
	if revoked {
		return true, nil
	}
	revoked, dbErr = b.revDB(ctx, SessionRevocationKey(sid))
	if dbErr != nil {
		return false, fmt.Errorf("%w: session %s: %w", ErrUnavailable, op, dbErr)
	}
	return revoked, nil
}

func (b *redisBackend) PutSession(ctx context.Context, sessionID string, payload []byte, ttl time.Duration) error {
	if err := b.client.Set(ctx, b.prefixStore+sessionID, payload, ttl); err != nil {
		return fmt.Errorf("session: put %s: %w", sessionID, err)
	}
	return nil
}

func (b *redisBackend) GetSession(ctx context.Context, sessionID string) ([]byte, bool, error) {
	payload, ok, err := b.client.Get(ctx, b.prefixStore+sessionID)
	if err == nil && ok {
		// single + DB 回退：Redis 恢复后仍以 DB 会话副本在否为准（登出故障
		// 期间删掉的 DB 会话不能让旧 Redis 会话键复活）；命中时确认 DB 行存在。
		if b.topo == TopologySingle && b.sessionDB != nil {
			_, found, dbErr := b.sessionDB(ctx, sessionID)
			if dbErr != nil {
				return nil, false, fmt.Errorf("%w: session db check: %w", ErrUnavailable, dbErr)
			}
			if !found {
				return nil, false, nil
			}
		}
		return payload, true, nil
	}
	if err == nil || b.dbFallbackAllowed("session_store") {
		if b.sessionDB != nil {
			if err != nil && b.metrics != nil {
				b.metrics.SessionDBFallbacks.WithLabelValues("session_store").Inc()
			}
			payload, found, dbErr := b.sessionDB(ctx, sessionID)
			if dbErr != nil {
				return nil, false, fmt.Errorf("%w: session db fallback: %w", ErrUnavailable, dbErr)
			}
			return payload, found, nil
		}
		if err == nil {
			return nil, false, nil
		}
	}
	if b.metrics != nil {
		b.metrics.SessionFailClosed.WithLabelValues("session_store").Inc()
	}
	return nil, false, fmt.Errorf("session: get %s: %w", sessionID, err)
}

func (b *redisBackend) DropSession(ctx context.Context, sessionID string) error {
	if err := b.client.Del(ctx, b.prefixStore+sessionID); err != nil {
		return fmt.Errorf("session: drop %s: %w", sessionID, err)
	}
	return nil
}

const rotateLua = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
	redis.call("DEL", KEYS[1])
	redis.call("SET", KEYS[2], ARGV[2], "PX", ARGV[3])
	return 1
end
return 0
`

func (b *redisBackend) RotateRefresh(ctx context.Context, oldToken, newToken, sessionID string, ttl time.Duration) error {
	v, err := b.client.Eval(ctx, rotateLua,
		[]string{b.prefixRefresh + oldToken, b.prefixRefresh + newToken},
		sessionID, sessionID, ttl.Milliseconds())
	if err != nil {
		return fmt.Errorf("session: rotate %s: %w", sessionID, err)
	}
	if n, _ := v.(int64); n == 0 {
		return ErrDenied
	}
	return nil
}

func (b *redisBackend) BindRefresh(ctx context.Context, token, sessionID string, ttl time.Duration) error {
	ok, err := b.client.SetNX(ctx, b.prefixRefresh+token, sessionID, ttl)
	if err != nil {
		return fmt.Errorf("session: bind refresh: %w", err)
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

// session.go：Session 平面——token 吊销、登录会话存储、刷新轮换。
// 策略唯一源 contracts/state-policies.yaml session 段（Go 常量镜像）：
//
//	token_verification = local_jwt（本地 RS256 校验，不经本包—— AuthN 组合原语）；
//	token_revocation / session_store：Redis + DB 回退（single: db_fallback_or_fail，
//	multi: fail_closed）；refresh_rotation：fail_closed（双拓扑）。
//
// single 拓扑启动期 Redis 未配置/不可达时，装配层选择 DB Backend（NewWithBackend，
// 由 identity 模块提供 SQL 实现）——会话/refresh/吊销全走 DB，不依赖 Redis；
// multi 仍强制 Redis 后端 fail-closed。
package session

import (
	"context"
	"errors"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/observability"
)

// OnUnavailable 是 Redis 不可用时的行为声明（镜像 contracts session 段）。
type OnUnavailable string

const (
	Allow            OnUnavailable = "allow"               // token_verification：本地校验天然可用
	DBFallbackOrFail OnUnavailable = "db_fallback_or_fail" // DB 回调注入则回退，否则 fail
	FailClosed       OnUnavailable = "fail_closed"         // 拒绝操作
)

// Topology 是部署拓扑。
type Topology string

const (
	TopologySingle Topology = "single"
	TopologyMulti  Topology = "multi"
)

// Policy 是单个面的降级声明。
type Policy struct {
	OnSingle      OnUnavailable
	OnMulti       OnUnavailable
	HasDBFallback bool // revocation/session_store 的 read_fallback: db（回调注入后生效）
}

// 镜像 contracts session 段的策略表。
var policies = map[string]Policy{
	"revocation":       {OnSingle: DBFallbackOrFail, OnMulti: FailClosed, HasDBFallback: true},
	"refresh_rotation": {OnSingle: FailClosed, OnMulti: FailClosed},
	"session_store":    {OnSingle: DBFallbackOrFail, OnMulti: FailClosed, HasDBFallback: true},
}

// PolicyFor 按面名取策略（未知名 fail-closed）。
func PolicyFor(face string) Policy {
	if p, ok := policies[face]; ok {
		return p
	}
	return Policy{OnSingle: FailClosed, OnMulti: FailClosed}
}

// ErrUnavailable 是 Redis 不可用且无 DB 回退（fail-closed）的错误。
var ErrUnavailable = errors.New("session: redis unavailable and no db fallback (fail-closed)")

// ErrDenied 是占用失败/已失效（非系统错误）。
var ErrDenied = errors.New("session: denied")

// —— DB 回退回调（ID-01 接表；nil=无回退） ——

// RevocationFallback 从 DB 查询 token 是否已吊销（read_fallback: db）。
type RevocationFallback func(ctx context.Context, jti string) (revoked bool, err error)

// SessionFallback 从 DB 读取会话负载（read_fallback: db）。
type SessionFallback func(ctx context.Context, sessionID string) ([]byte, bool, error)

// Client 是依赖的最小 Redis 面（适配见 redis_client.go）。
type Client interface {
	SetNX(ctx context.Context, key string, value any, ttl time.Duration) (bool, error)
	Exists(ctx context.Context, key string) (bool, error)
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error
	Del(ctx context.Context, keys ...string) error
	Eval(ctx context.Context, script string, keys []string, args ...any) (any, error)
	Ping(ctx context.Context) error
}

// Backend 是 Session 平面的语义化后端（Redis 与单机无 Redis 的 DB 实现）。
// 一次性 refresh 轮换由各后端原子实现（Redis Lua / DB 单事务）。
type Backend interface {
	Revoke(ctx context.Context, jti string, ttl time.Duration) error
	IsRevoked(ctx context.Context, jti string) (bool, error)
	PutSession(ctx context.Context, sessionID string, payload []byte, ttl time.Duration) error
	GetSession(ctx context.Context, sessionID string) ([]byte, bool, error)
	DropSession(ctx context.Context, sessionID string) error
	RotateRefresh(ctx context.Context, oldToken, newToken, sessionID string, ttl time.Duration) error
	BindRefresh(ctx context.Context, token, sessionID string, ttl time.Duration) error
}

// Store 是 Session 平面入口（构造后不可变；拓扑运行期不重解释）。
type Store struct {
	backend Backend
}

// New 创建 Redis 后端 Store（ns 键命名空间=<root>:<env>:sess——铁律 6 环境段，
// namespaces.yaml kernel_plane_keys 登记；DB 回退回调由注入—— ID-01
// 接表后传入，nil=无回退；metrics 为降级指标接线，可空）。
// 键含环境段后旧格式键（sess:*）不再读取——旧会话/刷新令牌一次性失效
// （本地开发可接受；多机滚动发布时需排空在线会话）。
func New(client Client, topo Topology, ns string, revDB RevocationFallback, sessionDB SessionFallback, metrics *observability.Metrics) *Store {
	if ns == "" {
		ns = "sess" // legacy 兼容（dev 单环境；生产必须注入——coordination.New 同惯例）
	}
	return &Store{backend: newRedisBackend(client, topo, ns, revDB, sessionDB, metrics)}
}

// NewWithBackend 创建使用显式语义后端的 Store（single 拓扑无 Redis 启动期
// 选择 DB 后端；multi 必须经 New 使用 Redis 后端，禁止 DB 回退）。
func NewWithBackend(backend Backend) *Store { return &Store{backend: backend} }

// DirectDB 报告后端是否直接持久化到 DB（DB 会话后端已写 admin_sessions 等表，
// identity 可跳过同表的 read-fallback 双写）。
func (s *Store) DirectDB() bool {
	if s == nil || s.backend == nil {
		return false
	}
	if b, ok := s.backend.(interface{ DirectDB() bool }); ok {
		return b.DirectDB()
	}
	return false
}

// Package database 提供连接管理、UnitOfWork（OnCommit/OnRollback）、模块迁移执行器与只读副本。
//
// 连接：默认单 PG（pgxpool）；只读副本可选（读流量显式路由，不做自动 SQL 解析）。
// 事务：WithinTx——ctx 传播（嵌套共享同一事务）；commit 成功后执行 OnCommit 回调
// （缓存失效等「commit 之后」的动作挂这里，G2）；rollback 后执行 OnRollback。
// 红线：禁跨模块 JOIN/事务（模块各自表/事务边界在模块内）；禁 GORM AutoMigrate；
// 复杂/批量查询用 pgx 原生，GORM CRUD 在各模块 adapters。
// 迁移：goose/v3 引擎 + 自研 runner 外壳（5 位号段/schema-seed 分离/checksum 拦截，
// docs/rules/migrations.md；CI check-migrations 的运行时对偶）。
package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/netyilei/netyadmin/internal/kernel/config"
	"github.com/netyilei/netyadmin/internal/kernel/observability"
)

// Pool 是主连接池（读写）。
type Pool struct {
	*pgxpool.Pool
	dsn     string
	metrics *observability.Metrics // 可空（nil=na_db_* 不计数；）
}

// Option 调整主连接池参数（New 可变参——既有调用零改动）。
type Option func(*pgxpool.Config)

// WithMaxConns 设置主池连接上限（0=保持 pgxpool 默认 max(4,NumCPU)——
// config.Database.MaxConns；装-A3 池旋钮）。
func WithMaxConns(n int) Option {
	return func(cfg *pgxpool.Config) {
		if n > 0 {
			cfg.MaxConns = int32(n)
		}
	}
}

// New 打开主连接池（fail-fast：启动期连通性校验 ping；metrics 为
// na_db_* 指标接线，可空——非 nil 时装配 pgx QueryTracer）。
func New(ctx context.Context, dsn string, metrics *observability.Metrics, opts ...Option) (*Pool, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("database: empty dsn")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("database: parse dsn: %w", err)
	}
	for _, opt := range opts {
		opt(cfg)
	}
	if metrics != nil {
		cfg.ConnConfig.Tracer = metricsTracer{m: metrics}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: new pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: ping: %w", err)
	}
	return &Pool{Pool: pool, dsn: dsn, metrics: metrics}, nil
}

// BuildDSN 从配置段构建 PostgreSQL DSN（密码经 Secret.Value 原值注入；仅装配用，不落日志）。
// 经 url.URL 构造：用户名/密码里的 @ : / ? # % 等保留字符按规则转义。
func BuildDSN(db config.Database) string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(db.User, db.Password.Value()),
		Host:   net.JoinHostPort(db.Host, strconv.Itoa(db.Port)),
		Path:   db.Name,
	}
	q := u.Query()
	q.Set("sslmode", db.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// Close 关闭主池。
func (p *Pool) Close() {
	if p.Pool != nil {
		p.Pool.Close()
	}
}

// observeTx 记录事务总时长与错误（result ∈ commit|rollback——
// commit 失败亦按 rollback 归类：事务未生效）。
func (p *Pool) observeTx(_ context.Context, result string, start time.Time, err error) {
	if p.metrics == nil {
		return
	}
	p.metrics.DBTxDuration.WithLabelValues(result).Observe(time.Since(start).Seconds())
	if err != nil {
		p.metrics.DBErrors.WithLabelValues(result).Inc()
	}
}

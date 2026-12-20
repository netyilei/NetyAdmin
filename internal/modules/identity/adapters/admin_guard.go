// admin_guard.go：超管守卫事务面——「超管判断 + 写入」在 PG advisory xact lock
// 内串行（并发禁用/删除最后两个超管时无锁会各自判定通过、双双提交=零超管）。
// 写法同 content 分类树 content:category-tree（事务内先取锁再判断再写）。
package adapters

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/modules/identity/domain"
)

// execer 是池与事务共用的执行面（UnitOfWork：ctx 携带事务时写入加入该事务）。
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// db 取当前执行面：UnitOfWork ctx 内走事务，否则走池（kernel/database 唯一写法）。
func (r *Repo) db(ctx context.Context) execer {
	if tx := database.TxFrom(ctx); tx != nil {
		return tx
	}
	return r.pool
}

// InAdminGuard 实现 domain.Repo：事务内先取 pg_advisory_xact_lock（事务结束自动
// 释放）再执行 fn；fn 返回错误即回滚（超管守卫拒绝=零写入）。
func (r *Repo) InAdminGuard(ctx context.Context, fn func(ctx context.Context) error) error {
	return database.WithinTx(ctx, r.pool, func(ctx context.Context) error {
		if _, err := database.TxFrom(ctx).Exec(ctx,
			`SELECT pg_advisory_xact_lock(hashtext($1))`, domain.SuperAdminLockKey); err != nil {
			return fmt.Errorf("identity: lock super admin guard: %w", err)
		}
		return fn(ctx)
	})
}

// ActiveAdminIDs 返回 ids 中处于启用状态的管理员 ID。
func (r *Repo) ActiveAdminIDs(ctx context.Context, ids []string) ([]string, error) {
	rows, err := r.db(ctx).Query(ctx,
		`SELECT id FROM admins WHERE id = ANY($1) AND status = $2 ORDER BY id`, ids, int16(domain.StatusActive))
	if err != nil {
		return nil, fmt.Errorf("identity: active admin ids: %w", err)
	}
	defer rows.Close()
	out := make([]string, 0, len(ids))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("identity: active admin ids scan: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

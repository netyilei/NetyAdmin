// dbsink.go：operation_logs DB Sink（AGENTS §11 admin 操作日志入 DB，
// 查询/保留/导出）。批量走 pgx.Batch + ON CONFLICT DO NOTHING（幂等可重试）；
// 整批失败返回错误由 Service 保留重试，Sink 无状态无重试。
package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/modules/audit/domain"
)

// DBSink 是 operation_logs 表的批量写入端点（pool/clock 构造期注入）。
type DBSink struct {
	pool  *database.Pool
	clock primitives.Clock // created_at 兜底补值（业务时间；nil=SystemClock）
}

// NewDBSink 创建（pool 非空——由模块装配在 AttachDB 后构造）。
func NewDBSink(pool *database.Pool) *DBSink { return &DBSink{pool: pool} }

// Name 实现 Sink。
func (s *DBSink) Name() string { return "db" }

// auditInsertSQL 是幂等批量写入语句（ON CONFLICT id DO NOTHING——网络
// 不确定时 Service 重试同一批不会重复/报错；Sink 契约要求整体幂等）。
const auditInsertSQL = `INSERT INTO operation_logs
	(id, type, actor_type, actor_id, action, resource, result, biz_code, ip,
	 user_agent, request_id, trace_id, node_id, detail, created_at)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
	ON CONFLICT (id) DO NOTHING`

// Flush 批量幂等写入（单事务批量 INSERT；网络结果不确定时重试安全）。
func (s *DBSink) Flush(ctx context.Context, records []domain.Record) error {
	if len(records) == 0 {
		return nil
	}
	var now time.Time
	if s.clock != nil {
		now = s.clock.Now().UTC()
	} else {
		now = time.Now().UTC()
	}
	return database.WithinTx(ctx, s.pool, func(ctx context.Context) error {
		tx := database.TxFrom(ctx)
		batch := &pgx.Batch{}
		for _, r := range records {
			created := r.CreatedAt
			if created.IsZero() {
				created = now
			}
			detail, err := json.Marshal(orEmptyMap(r.Detail))
			if err != nil {
				return fmt.Errorf("audit: dbsink marshal detail %s: %w", r.ID, err)
			}
			batch.Queue(auditInsertSQL,
				r.ID, int16(r.Type), r.ActorType, r.ActorID, r.Action, r.Resource, r.Result,
				r.BizCode, r.IP, r.UserAgent, r.RequestID, r.TraceID, r.NodeID,
				detail, created)
		}
		br := tx.SendBatch(ctx, batch)
		for range records {
			if _, err := br.Exec(); err != nil {
				closeErr := br.Close()
				base := fmt.Errorf("audit: dbsink insert %d records: %w", len(records), err)
				if closeErr != nil {
					return errors.Join(base, fmt.Errorf("audit: dbsink batch close: %w", closeErr))
				}
				return base
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("audit: dbsink batch close: %w", err)
		}
		return nil
	})
}

func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

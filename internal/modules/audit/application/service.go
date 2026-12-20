// service.go：审计服务编排——Sink 注册表 + 异步批量 + 保留清理 job。
// 语义：Write 异步入有界队列（满 → 同步降级直写，审计不丢；丢弃=违规，计数告警）；
// flush loop 定时/定量批量投递 Sink；Close 排空残余。记录只产生一次。
// goroutine 惯例与 scheduler 一致（named loop + wg + recover；不提供 kernel.GoSafe
// 统一封装——各模块自带此惯例，本函数为范例）。
package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/modules/audit/domain"
)

// Config 是服务参数（config.audit 段绑定，module.go 注入）。
type Config struct {
	RetentionDays int `yaml:"retention_days"` // operation_logs 保留天数（observability.md §1 基线 180）
	// 批量参数无具名消费者调优诉求（G1-15），固定为常量不设配置项。
}

const (
	flushBatchSize = 200             // 单批上限
	flushInterval  = 2 * time.Second // 定时 flush 周期
	flushTimeout   = 5 * time.Second // 单轮 sink Flush 截止（防慢/挂 sink 阻塞 loop 与 Close）
	queueSize      = 4096            // 有界队列上限
)

// ErrClosed 是关停后写入的错误（调用方应停止产生审计而非重试）。
var ErrClosed = errors.New("audit: service closed")

// Service 是审计编排入口（AttachDB 后 Start；Close 排空）。
type Service struct {
	cfg    Config
	logger *slog.Logger
	clock  primitives.Clock

	mu    sync.RWMutex
	sinks []domain.Sink
	ch    chan domain.Record
	// pending 是上一轮 flush 失败待重试的（只由 flush loop / Close 访问）。
	// 失败保持在队头重试——不丢弃、不越过它消费新队列（审计有序不丢）。
	pending []domain.Record

	drainMu   sync.RWMutex // Write(读)/Close 排空(写) 互斥——竞态丢记录根修
	wg        sync.WaitGroup
	closeOnce sync.Once
	done      chan struct{}
	closed    atomic.Bool
}

// New 创建（logger 必填；clock 可空默认 SystemClock——测试注入）。
func New(cfg Config, logger *slog.Logger, clock primitives.Clock) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = primitives.SystemClock{}
	}
	return &Service{
		cfg:    cfg,
		logger: logger,
		clock:  clock,
		ch:     make(chan domain.Record, queueSize),
		done:   make(chan struct{}),
	}
}

// RegisterSink 注册写入端点（Start 前完成；重复名 fail）。
func (s *Service) RegisterSink(sink domain.Sink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ex := range s.sinks {
		if ex.Name() == sink.Name() {
			return fmt.Errorf("audit: duplicate sink %q", sink.Name())
		}
	}
	s.sinks = append(s.sinks, sink)
	return nil
}

// Start 启动 flush loop（goroutine 惯例：named loop + wg + panic recover）。
// ctx 仅 trace 传播——生命周期由 s.done 驱动（Close 关停）：装配钩子 ctx 传
// 进来会在钩子返回时被 cancel，flush loop 监听它即挂死（code-audit P0 实证：
// db-connect 钩子 ctx → 3s 内 0 次 flush），故 WithoutCancel 隔离。
func (s *Service) Start(ctx context.Context) {
	if s.closed.Load() {
		return
	}
	loopCtx := context.WithoutCancel(ctx) //nolint:govet // 生命周期归 s.done，非调用方 ctx
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if p := recover(); p != nil {
				s.logger.Error("audit: flush loop panic", "panic", fmt.Sprint(p))
			}
		}()
		s.flushLoop(loopCtx)
	}()
}

// flushLoop 定时/定量批量投递（退出仅由 Close 的 done 驱动；残余由 Close 排空）。
func (s *Service) flushLoop(ctx context.Context) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.flushAvailable(ctx)
		}
	}
}

// flushAvailable 非阻塞取尽当前队列（≤单批上限）投递。上一批失败时先重试
// 待投递，成功后再消费新记录（失败保持在队头，不丢审计）。
func (s *Service) flushAvailable(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	if len(s.pending) > 0 {
		if err := s.dispatch(ctx, s.pending); err != nil {
			return // 保留 pending，下个 flush 周期继续重试
		}
		s.pending = nil
	}
	batch := make([]domain.Record, 0, flushBatchSize)
	for len(batch) < flushBatchSize {
		select {
		case r := <-s.ch:
			batch = append(batch, r)
			continue
		default:
		}
		break
	}
	if len(batch) == 0 {
		return
	}
	if err := s.dispatch(ctx, batch); err != nil {
		s.pending = append(s.pending[:0], batch...)
	}
}

// dispatch 批量投递全部 sink（单 sink 失败不阻断其余，错误聚合返回——调用方
// 保留重试；所有 Sink 契约要求 Flush 幂等，因此重试对已成功 sink 安全）。
func (s *Service) dispatch(ctx context.Context, batch []domain.Record) error {
	if len(batch) == 0 {
		return nil
	}
	s.mu.RLock()
	sinks := append([]domain.Sink(nil), s.sinks...)
	s.mu.RUnlock()
	var errs []error
	for _, sink := range sinks {
		if err := sink.Flush(ctx, batch); err != nil {
			s.logger.Error("audit: sink flush failed", "sink", sink.Name(), "count", len(batch), "err", err)
			errs = append(errs, fmt.Errorf("audit sink %s: %w", sink.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// Write 异步入队（满 → 同步降级直写全部 sink：审计不丢，代价是调用方延迟；
// 关停后 ErrClosed）。
// 入队与排空互斥见 drainMu（code-audit 竞态窗口内入队即无人读=静默丢）。
// 降级直写用独立预算 ctx——调用方 ctx 可能已取消，取消的 ctx 直写必败（P1 实证）。
func (s *Service) Write(ctx context.Context, r domain.Record) error {
	s.drainMu.RLock()
	defer s.drainMu.RUnlock()
	if s.closed.Load() {
		return ErrClosed
	}
	if r.ID == "" {
		r.ID = primitives.NewULID(primitives.SystemClock{})
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = s.clock.Now().UTC()
	}
	select {
	case s.ch <- r:
		return nil
	default:
		s.logger.Warn("audit: queue full, sync fallback", "action", r.Action)
		fbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.dispatch(fbCtx, []domain.Record{r})
	}
}

// Close 排空残余并关停（幂等；bootstrap BeforeShutdown 段调用）。
// 先重试 pending，再排空队列；任何失败聚合返回（调用方感知审计未完全落盘）。
func (s *Service) Close(context.Context) error {
	s.drainMu.Lock() // 阻塞新 Write 入队，排空无并发写
	defer s.drainMu.Unlock()
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		close(s.done)
	})
	s.wg.Wait() // flush loop 退出

	deadlineCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var errs []error
	if len(s.pending) > 0 {
		if err := s.dispatch(deadlineCtx, s.pending); err != nil {
			errs = append(errs, err)
		}
		s.pending = nil
	}
	batch := make([]domain.Record, 0, flushBatchSize)
	for {
		select {
		case r := <-s.ch:
			batch = append(batch, r)
			if len(batch) >= flushBatchSize {
				if err := s.dispatch(deadlineCtx, batch); err != nil {
					errs = append(errs, err)
				}
				batch = batch[:0]
			}
		default:
			if len(batch) > 0 {
				if err := s.dispatch(deadlineCtx, batch); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		}
	}
}

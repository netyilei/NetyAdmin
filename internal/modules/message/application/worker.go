// worker.go：异步发送 worker——sendLoop/attempt 状态机面。
// 拆分自 service.go（R7 红线 #14：单文件 400 行警告线）。
package application

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/netyilei/netyadmin/internal/modules/message/domain"
)

// sendLoop 是发送 worker（goroutine 惯例：named loop+panic 隔离；单 worker
// 保序——SMTP 串行投递）。recover 在循环内：单次 panic 不杀 worker（联测
// 审计 D7——recover 在循环外=panic 后 worker 永久退出）。
func (s *Service) sendLoop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stop:
			return
		case rec := <-s.queue:
			s.metrics.SetQueueDepth(len(s.queue))
			s.safeAttempt(rec)
		}
	}
}

// safeAttempt 单次发送的 panic 隔离边界。
func (s *Service) safeAttempt(rec *domain.SendRecord) {
	if s.workerCtx == nil {
		s.logger().Error("message: worker context not configured", "record", rec.ID)
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.logger().Error("message: send attempt panic", "record", rec.ID, "panic", fmt.Sprint(r))
		}
	}()
	s.attempt(s.workerCtx, rec)
}

// attempt 执行一次发送（claim CAS 抢占 → 驱动调用 → 状态回写）。
// 修正：worker 与 RetryJob 并发对同一记录 attempt=双投——先 CAS 抢占
// （retries 期望值匹配），抢不到=他方在发，直接返回。
// 发送/抢占受 ctx 截止约束（15s）；状态回写用独立短超时（不随父 ctx 取消），
// 避免超时/关停时已投递却未置 sent 的记录滞留 sending 租约后被重投。
const (
	attemptTimeout     = 15 * time.Second
	statusWriteTimeout = 5 * time.Second
)

func (s *Service) attempt(parent context.Context, rec *domain.SendRecord) {
	ctx, cancel := context.WithTimeout(parent, attemptTimeout)
	defer cancel()
	claimed, err := s.repo.Records.Claim(ctx, rec.ID, rec.Retries)
	if err != nil {
		s.logUpdateErr(rec.ID, "claim", err)
		return
	}
	if !claimed {
		return // 他方已抢占 / 重试已穷尽（并发 attempt 语义）
	}
	rec.Retries++ // claim 已推进
	if rec.Retries > domain.MaxRetries {
		// 过期 sending 且 retries 已达上限：拥抱超过重试预算的崩溃态为 failed，
		// 不再无限重投。
		if uerr := s.updateAttemptStatus(parent, rec, domain.RecordFailed, "send lease expired after max retries"); uerr != nil {
			s.logUpdateErr(rec.ID, "status(stale-sending)", uerr)
		}
		return
	}
	d, err := s.registry.Active(rec.Channel)
	if err != nil {
		s.metrics.IncSendFailed(string(rec.Channel))
		if uerr := s.updateAttemptStatus(parent, rec, domain.RecordFailed, "no active driver"); uerr != nil {
			s.logUpdateErr(rec.ID, "status(no-driver)", uerr)
		}
		return
	}
	err = d.Send(ctx, domain.Outbound{To: rec.Target, Subject: rec.Subject, Body: rec.Body})
	if err == nil {
		now := s.now()
		if uerr := s.updateAttemptStatus(parent, rec, domain.RecordSent, ""); uerr != nil {
			s.logUpdateErr(rec.ID, "status(sent)", uerr)
		}
		rec.Status, rec.SentAt = domain.RecordSent, &now
		return
	}
	status := domain.RecordFailed
	if rec.Retries < domain.MaxRetries {
		status = domain.RecordPending // retry Job 重投
	}
	s.metrics.IncSendFailed(string(rec.Channel))
	if uerr := s.updateAttemptStatus(parent, rec, status, err.Error()); uerr != nil {
		s.logUpdateErr(rec.ID, "status(failed)", uerr)
	}
	if s.errorLog != nil {
		s.errorLog.Error("message: send failed", "record", rec.ID, "channel", rec.Channel, "err", err)
	}
}

// updateAttemptStatus 独立短超时回写终态/重试态（父 ctx 取消/发送超时后仍
// 必须落库，否则 sending 租约到期会被 RetryJob 重投）；WithoutCancel 保留
// trace/值并解除取消，独立超时兜底。
func (s *Service) updateAttemptStatus(parent context.Context, rec *domain.SendRecord, status int16, msg string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), statusWriteTimeout)
	defer cancel()
	return s.repo.Records.UpdateStatus(ctx, rec.ID, status, rec.Retries, msg)
}

// logUpdateErr 状态回写失败告警（reliability：禁静默吞——记录恒 pending 由
// retry Job 重扫，但需可观测）。
func (s *Service) logUpdateErr(recordID, op string, err error) {
	if s.errorLog != nil {
		s.errorLog.Error("message: record status update failed", "record", recordID, "op", op, "err", err)
	}
}

func (s *Service) logger() *slog.Logger {
	if s.accessLog != nil {
		return s.accessLog
	}
	return slog.Default()
}

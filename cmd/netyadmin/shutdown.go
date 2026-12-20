// shutdown.go：优雅关停步骤（拆自原 main.go run() 的 Shutdown 闭包；审计 #49）。
package main

import (
	"context"
	"errors"
	"fmt"
)

// shutdown 按依赖顺序排空运行态：传输停收 → WS/实时面 → 网关终桶 →
// bus → 调度 → 缓存 → 审计 flush（独立 ctx）→ DB → 日志（tracing 在
// AfterShutdown 段最后 flush）。各步骤独立执行，任一步失败不跳过后续释放。
func (r *runtime) shutdown(ctx context.Context) error {
	var errs []error
	addErr := func(name string, err error) {
		if err != nil {
			r.logger.Warn("shutdown step failed", "step", name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	addErr("transport shutdown", r.transportSrv.Shutdown(ctx))
	if r.adminWS != nil {
		r.adminWS.Stop()
	}
	if r.gatewayWS != nil {
		r.gatewayWS.Stop()
	}
	if r.clientWS != nil {
		r.clientWS.Stop()
	}
	if r.mods != nil && r.mods.realtime != nil {
		r.mods.realtime.CloseAll(ctx)
	}
	if r.mods != nil && r.mods.gw != nil && r.mods.gw.Stats() != nil {
		r.mods.gw.Stats().Close() //  终桶快照落文件
	}
	addErr("bus close", r.busInst.Close())
	if r.schedInst != nil {
		addErr("scheduler close", r.schedInst.Close())
	}
	addErr("cache close", r.cacheStore.Close())
	if r.auditSvc != nil {
		// 独立排空预算：不继承 shutdown ctx（transport 排空失败/超时不得挤掉审计 flush）
		auditCtx, auditCancel := context.WithTimeout(context.Background(), shutdownAuditBudget)
		addErr("audit flush close", r.auditSvc.Close(auditCtx))
		auditCancel()
	}
	if r.dbPool != nil {
		r.dbPool.Close()
	}
	addErr("log close", r.logMgr.Close())
	return errors.Join(errs...)
}

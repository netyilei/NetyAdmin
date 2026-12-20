// @title NetyAdmin Admin API
// @version 1.0.0
// @description 管理端 API 契约（adminapi 面；swag init --v3.1 生成入库 contracts/openapi）
// @BasePath /admin/v1
// @schemes http https
//
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description 管理端/客户端 Bearer token：`Authorization: Bearer <access_token>`（登录端点换取；refresh 用 refresh_token）
// 网关面 HMAC 四头（X-NA-App-Id / X-NA-Timestamp / X-NA-Nonce / X-NA-Signature）由
// split-openapi.mjs 注入 GatewayHMAC scheme（swag v2 单 definition 限制——生成物仅保一块）。
//
// main.go：netyadmin 入口——全组件装配编排：
// 配置/日志（runtime.initBase）→ 状态平面/总线/调度/限流（initState）→
// 模块装配与 bootstrap hooks（assemble）→ 传输面与接入面路由（mountTransportAndRoutes）
// → 运行与优雅关停（shutdown.go）。`-mode=migrate|reset-password` 子命令见 migrate.go。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/transport"
)

// 版本信息由构建期 ldflags 注入：-X main.version=... -X main.commit=...
var (
	version = "0.0.0-dev"
	commit  = "none"
)

// AfterBootstrap 钩子优先级（降序执行）：db-connect(10) 先于 bus-start(5)——
// bus Start 的 Outbox relay 依赖 AttachDB 的池。
const (
	hookPrioDBConnect       = 10
	hookPrioBusStart        = 5
	hookPrioSchedulerStart  = 4
	hookPrioTracingShutdown = -5 // AfterShutdown 段：span 最后 flush（审计 #15）
	// shutdownAuditBudget 是审计 flush 的独立排空预算（不继承 shutdown ctx）。
	shutdownAuditBudget = 15 * time.Second

	// db-connect 段包含 DB 建池 + 全部模块 AttachDB（rbac 初始策略装载自身
	// 30s 上限等）——必须显式放宽，不能被 hooks 默认 2s 截断。
	startupDBHookTimeout = 60 * time.Second

	// 公开端点限流参数（security.md §5 公开 API 必须限流；策略已登记
	// contracts/state-policies.yaml）。
	loginRateLimit  = 10
	loginRateWindow = time.Minute
	// api_rule 基线限流（RPC 路由组——内部调用受限流约束；基线值保守）。
	apiRuleRateLimit        = 600
	apiRuleRateWindow       = time.Minute
	contentPublicReadLimit  = 300
	contentPublicReadWindow = time.Minute
)

func main() {
	showVersion := flag.Bool("version", false, "打印版本信息后退出")
	mode := flag.String("mode", "serve", "运行模式：serve（默认）| migrate（迁移子命令，配 -migrate-action）| reset-password（运维重置密码，配 -username）")
	migrateAction := flag.String("migrate-action", "up", "迁移动作（-mode=migrate 时）：up|status")
	username := flag.String("username", "", "目标管理员用户名（-mode=reset-password 必填）")
	configPath := flag.String("config", "config.yaml", "配置文件路径（不存在则用默认值+env）")
	addr := flag.String("addr", "", "HTTP 监听地址（覆盖 config.server.http_port）")
	flag.Parse()

	if *showVersion {
		fmt.Printf("netyadmin %s (commit %s)\n", version, commit)
		return
	}
	if *mode == "migrate" {
		os.Exit(runMigrate(*migrateAction, *configPath))
	}
	if *mode == "reset-password" {
		os.Exit(runResetPassword(*username, *configPath))
	}
	os.Exit(run(*configPath, *addr))
}

// gatewayGroupFor 组装网关业务组（/gateway/v1）：组级中间件仅业务链，不挂
// api_rule——限流=gateway_app 应用维度（edge quota，NAT 误伤裁决）。
func gatewayGroupFor(srv *transport.Server) gin.IRouter {
	return srv.Group("/gateway/v1")
}

// rpcHostGroupFor 组装内部 RPC 宿主组：保留 api_rule 基线（内部调用受限流约束）。
func rpcHostGroupFor(srv *transport.Server, rlRPC gin.HandlerFunc) gin.IRouter {
	return srv.Group("", rlRPC)
}

// run 装配并运行；返回退出码。
func run(configPath, addrFlag string) int {
	r := &runtime{configPath: configPath, addrFlag: addrFlag}
	if err := r.initBase(); err != nil {
		if r.logMgr != nil {
			r.logMgr.Close()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer r.logMgr.Close()

	if err := r.initState(); err != nil {
		r.logger.Error("startup failed", "err", err)
		return 1
	}
	if err := r.assemble(); err != nil {
		r.logger.Error("startup failed", "err", err)
		return 1
	}
	if err := r.mountTransportAndRoutes(); err != nil {
		r.logger.Error("startup failed", "err", err)
		return 1
	}
	r.logger.Info("netyadmin starting", "env", r.cfg.Server.Env, "http_port", addrOf(r.cfg.Server.HTTPPort, addrFlag))

	err := r.app.Run(signalContext(), func(ctx context.Context) error {
		return r.transportSrv.ListenAndServe()
	}, r.shutdown)
	if err != nil {
		r.logger.Error("netyadmin exited with error", "err", err)
		return 1
	}
	r.logger.Info("netyadmin stopped")
	return 0
}

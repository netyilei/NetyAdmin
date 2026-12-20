// admin_routes.go：管理端/诊断/RPC 宿主三组 bootstrap 路由钩子与诊断数据面
// 注册（拆自原 main.go adminapi-routes 大闭包；审计 #49）。
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/security/captcha"
	"github.com/netyilei/netyadmin/internal/kernel/state/health"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	"github.com/netyilei/netyadmin/internal/kernel/transport/rpc"
	auditapp "github.com/netyilei/netyadmin/internal/modules/audit/application"
	identityadapters "github.com/netyilei/netyadmin/internal/modules/identity/adapters"
	portrpc "github.com/netyilei/netyadmin/internal/modules/rbac/api/rpc"
	"github.com/netyilei/netyadmin/internal/modules/realtime/session"
	usersadapters "github.com/netyilei/netyadmin/internal/modules/users/adapters"
	usersapp "github.com/netyilei/netyadmin/internal/modules/users/application"
)

// mountOpsRoutes 注册 ops 面（pprof 等：/debug/pprof；RBAC admin.system.diagnostics 守卫）。
func (r *runtime) mountOpsRoutes(ctx context.Context) error {
	opsVerifier, err := r.mods.identity.AccessVerifier()
	if err != nil {
		return fmt.Errorf("ops routes verifier: %w", err)
	}
	opsDeny := func(c *gin.Context, p authn.Principal, perm, reason string) {
		onDenyAudit(r.auditSvc)(c, p, perm, reason)
	}
	if err := registerOpsRoutes(r.transportSrv, r.cfg, identityadapters.AuthMiddleware(opsVerifier),
		r.mods.rbac.Service().Authorizer(), opsDeny); err != nil {
		return fmt.Errorf("ops routes: %w", err)
	}
	return nil
}

// mountAdminRoutes 注册 /admin/v1 全部路由（公开/authed 分组 + 各模块 + 静态 SPA +
// admin/gateway WS）。操作审计挂组级；authed 组挂 authn + 幂等键占位。
func (r *runtime) mountAdminRoutes(ctx context.Context) error {
	if !r.httpGates {
		r.logger.Info("adminapi gate skipped (role)", "role", r.cfg.Deployment.Role)
		return nil
	}
	cfg := r.cfg
	mods := r.mods
	logger := r.logger

	adminGroup := r.transportSrv.Group("/admin/v1", operationAuditMiddleware(r.auditSvc))
	verifier, err := mods.identity.AccessVerifier()
	if err != nil {
		return err
	}
	publicGroup := adminGroup.Group("/auth") // 公开：login/refresh（组内限流）
	authedGroup := adminGroup.Group("", identityadapters.AuthMiddleware(verifier), r.transportSrv.Idempotency())
	publicCfgGroup := adminGroup.Group("") // 公开：/configs/public（免鉴权读面）

	authorizer, err := bindAuthorizer(r.registry.Services, cfg.Binding,
		func(baseURLs []string) (authz.Authorizer, error) {
			client, err := rpc.NewClient(rpc.ClientOptions{
				Signer: r.signingKeys.Signer(), ServiceID: cfg.Deployment.ServiceName,
				Endpoints: baseURLs, Metrics: r.metrics,
			})
			if err != nil {
				return nil, err
			}
			return portrpc.NewRemoteAuthorizer(client), nil
		})
	if err != nil {
		return err
	}
	onDeny := onDenyAudit(r.auditSvc)

	// 登录验证码：coord 可用走 Redis；single 无 Redis 降级进程内（多机由
	// db-connect fail-fast 拒启；运行期 Redis 故障=校验失败 fail-closed）。
	loginCaptcha := captcha.New(captcha.Options{
		RedisAddr: cfg.Redis.Addr,
		RedisDB:   cfg.Redis.DB,
		Namespace: captchaNamespace(cfg),
		Memory:    r.coord == nil,
	})
	if r.coord == nil {
		logger.Warn("login captcha: memory store fallback (redis unavailable, single topology only)")
	}
	if err := mods.identity.RegisterAdminRoutes(publicGroup, authedGroup, authorizer, onDeny, r.rlLogin, loginCaptcha); err != nil {
		return err
	}
	if err := mods.rbac.RegisterAdminRoutes(authedGroup, authorizer, onDeny); err != nil {
		return err
	}
	if err := mods.audit.RegisterAdminRoutes(authedGroup, authorizer, onDeny); err != nil {
		return err
	}
	if err := mods.configcenter.RegisterAdminRoutes(publicCfgGroup, authedGroup, authorizer, onDeny); err != nil {
		return err
	}
	if mods.gw != nil {
		if err := mods.gw.RegisterAdminRoutes(authedGroup, authorizer, onDeny); err != nil {
			return err
		}
	}
	if mods.message != nil {
		if err := mods.message.RegisterAdminRoutes(authedGroup, authorizer, onDeny); err != nil {
			return err
		}
		if mods.message.SendEnabled() {
			RegisterSMTPConfigRoutes(authedGroup, SMTPDeps{
				Config: cfg, Configs: mods.configcenter.Service(), Message: mods.message,
			}, authorizer, onDeny)
		}
	}
	if mods.storage != nil {
		if err := mods.storage.RegisterAdminRoutes(authedGroup, authorizer, onDeny); err != nil {
			return err
		}
	}
	if mods.content != nil {
		if err := mods.content.RegisterAdminRoutes(authedGroup, authorizer, onDeny); err != nil {
			return err
		}
	}
	if r.schedulerEnabled {
		RegisterTaskcenterRoutes(authedGroup, r.schedInst, mods.configcenter.Service(), authorizer, onDeny)
	}
	RegisterBusDLQRoutes(authedGroup, r.busInst, authorizer, onDeny)
	RegisterObservabilityRoutes(authedGroup, ObservabilityDeps{
		Metrics:    r.metrics,
		NodeID:     cfg.Deployment.NodeID,
		Thresholds: r.obsThresholds,
		State: func() string {
			return string(health.ResolveMode(cfg.Deployment.Topology, cfg.State.Mode,
				redisAddr(cfg) != "", r.redisOK))
		},
	}, authorizer, onDeny)

	// static/SPA（admin/dist 产物；NoRoute 分流：API 前缀/非 GET 统一信封 404，
	// 其余走静态文件或 index.html fallback——前端 history 路由）。
	staticDir := "admin/dist"
	if st, serr := os.Stat(staticDir); serr == nil && st.IsDir() {
		r.transportSrv.Engine().NoRoute(func(c *gin.Context) {
			p := c.Request.URL.Path
			apiPrefixes := []string{"/admin/", "/client/", "/gateway/", "/internal/", "/v1/", "/geeker/", "/health", "/metrics"}
			if c.Request.Method != http.MethodGet {
				transport.FailOf(c, errorx.New(errorx.CodeNotFound))
				return
			}
			for _, pre := range apiPrefixes {
				if strings.HasPrefix(p, pre) {
					transport.FailOf(c, errorx.New(errorx.CodeNotFound))
					return
				}
			}
			f := filepath.Join(staticDir, filepath.Clean("/"+p))
			if st, ferr := os.Stat(f); ferr == nil && !st.IsDir() {
				c.File(f)
				return
			}
			c.File(filepath.Join(staticDir, "index.html"))
		})
		logger.Info("admin static spa mounted", "dir", staticDir)
	}
	if mods.users != nil {
		svc, rerr := module.ResolveAs[*usersapp.Service](r.registry.Services, "users.Service")
		if rerr != nil {
			return rerr
		}
		usersadapters.RegisterAdminRoutes(authedGroup, usersadapters.AdminDeps{
			Service: svc, Authorizer: authorizer, OnDeny: onDeny,
		})
	}

	// Admin WS：ticket 签发挂 authed 组；upgrade 挂公开面（一次性 ticket 还原身份）；
	// 频道 ACL=admin 权限码 + 私有频道仅本人；连接级审计走 wsAuditHooks。
	if mods.realtime != nil && mods.realtime.CoreEnabled() && mods.realtime.Cfg().Enabled && mods.realtime.Tickets() != nil {
		wsAdmin, err := newAdminWSSurface(mods.realtime, cfg, authorizer, r.logMgr, r.metrics, logger)
		if err != nil {
			return err
		}
		wsAdmin.Start(context.WithoutCancel(ctx))
		wsAdmin.MountTicket(authedGroup)
		wsAdmin.MountUpgrade(adminGroup)
		r.transportSrv.AllowWSUpgrade(adminWSUpgradePath)
		r.adminWS = wsAdmin
	} else {
		logger.Info("admin ws surface skipped (realtime disabled or profile excluded)")
	}

	// Gateway（/gateway/v1——edge HMAC 管线；nonce/IPAC 注入；单一分派器承载
	// WS/平台端点/业务 API）。限流=gateway_app 应用维度，不挂 api_rule。
	if mods.gw != nil && mods.gw.EdgeEnabled() {
		gatewayGroup := gatewayGroupFor(r.transportSrv)
		edgeAuth, apiGate, err := mods.gw.EdgePipeline(r.coord, mods.gw.IPACChecker(), r.metrics)
		if err != nil {
			return err
		}
		var gwWS *session.Surface
		mods.gw.Service().SetSnapshotHook(func(context.Context) {
			kickRevokedGatewayAppConns(gwWS, mods.gw.Service())
		})
		if mods.realtime != nil && mods.realtime.GatewayEnabled() && mods.realtime.Cfg().Enabled && mods.realtime.Tickets() != nil {
			w, err := newGatewayWSSurface(mods.realtime, cfg, mods.gw.Service(), r.logMgr, r.metrics, logger)
			if err != nil {
				return err
			}
			w.Start(context.WithoutCancel(ctx))
			r.transportSrv.AllowWSUpgrade(gatewayWSUpgradePath)
			gwWS = w
			r.gatewayWS = w
		}
		gatewayGroup.Any("/*path", gatewayDispatcher(edgeAuth, apiGate, gwWS, mods.gw.Service(), mods.gw.RecordingStats(),
			newGatewayForwarder(addrOf(cfg.Server.HTTPPort, r.addrFlag), cfg.Server.HTTPPort), r.edgeToken))
	}
	return nil
}

// mountDiagnosticsRoutes 注册诊断面（RBAC admin.system.diagnostics；role 无关）。
func (r *runtime) mountDiagnosticsRoutes(ctx context.Context) error {
	verifier, err := r.mods.identity.AccessVerifier()
	if err != nil {
		return err
	}
	adminRoot := r.transportSrv.Group("/admin/v1", identityadapters.AuthMiddleware(verifier))
	RegisterDiagnosticsRoutes(adminRoot, r.diagnostics, r.mods.rbac.Service().Authorizer(), onDenyAudit(r.auditSvc))
	return nil
}

// mountRPCHost 注册内部 RPC 宿主（service verifier + 调用方白名单 fail-closed）。
func (r *runtime) mountRPCHost(ctx context.Context) error {
	cfg := r.cfg
	serviceVerifier, err := authn.NewServiceVerifier(authn.ServiceOptions{
		BaseOptions: authn.BaseOptions{PublicKeys: r.signingKeys.Verifiers()},
	})
	if err != nil {
		return err
	}
	allow := rpc.NewAllowList(cfg.RPC.AllowedCallers...)
	if len(cfg.RPC.AllowedCallers) > 0 {
		if err := reconcileAllowedCallerRoles(ctx, r.mods.rbac, cfg.RPC.AllowedCallers, r.logger); err != nil {
			r.logger.Warn("rpc allowed_callers 对账失败（不阻断启动）", "err", err)
		}
	}
	rpcSrv, err := rpc.NewServer(rpc.ServerOptions{
		Verifier: serviceVerifier, Allow: allow, Metrics: r.metrics,
		OnAccess: onAccessAudit(func() *auditapp.Service { return r.auditSvc }),
	})
	if err != nil {
		return err
	}
	if err := r.mods.rbac.RegisterRPC(rpcSrv); err != nil {
		return err
	}
	rpcSrv.Mount(rpcHostGroupFor(r.transportSrv, r.rlRPC))
	r.logger.Info("rpc host mounted", "allowed_callers", len(cfg.RPC.AllowedCallers))
	return nil
}

// registerDiagnosticsData 注册诊断数据面七类采集器（observability.md §5）。
func (r *runtime) registerDiagnosticsData() {
	cfg := r.cfg
	registry := r.registry
	diagnostics := r.diagnostics
	diagnostics.Register("modules", func(context.Context) any { return registry.Started() })
	diagnostics.Register("bindings", func(context.Context) any { return registry.Services.Snapshot() })
	diagnostics.Register("hooks", func(context.Context) any { return r.app.Hooks() })
	diagnostics.Register("bus", func(context.Context) any { return r.busInst.Snapshot() })
	diagnostics.Register("events", func(context.Context) any { return registry.EventsSnapshot() })
	diagnostics.Register("scheduler", func(context.Context) any {
		if r.schedInst == nil {
			return nil
		}
		return r.schedInst.Catalog()
	})
	diagnostics.Register("config", func(context.Context) any { return cfg.Diagnostics() })
	diagnostics.Register("config_dynamic", func(context.Context) any {
		w := r.mods.configcenter.Watcher()
		return map[string]any{
			"version": r.mods.configcenter.Service().Version(),
			"loaded":  w.Loaded(),
			"keys":    len(w.Snapshot()),
		}
	})
	diagnostics.Register("capabilities", func(context.Context) any { return r.capPlan })
	diagnostics.Register("realtime", func(context.Context) any {
		if r.mods.realtime == nil {
			return map[string]any{"conns": 0, "channels": 0, "subscriptions": 0, "enabled": false}
		}
		chans, subs := r.mods.realtime.Hub().ChannelStats()
		return map[string]any{"conns": r.mods.realtime.Hub().Count(), "channels": chans, "subscriptions": subs}
	})
	diagnostics.Register("state", func(context.Context) any {
		mode := health.ResolveMode(cfg.Deployment.Topology, cfg.State.Mode, redisAddr(cfg) != "", r.redisOK)
		return map[string]any{
			"mode":     string(mode),
			"describe": health.Describe(mode),
			"topology": cfg.Deployment.Topology,
			"redis":    map[string]any{"configured": redisAddr(cfg) != "", "reachable": r.redisOK, "db": cfg.Redis.DB, "prefix": cfg.Redis.Prefix},
			"coordination_prefix": func() string {
				if r.coord != nil {
					return coordNamespace(cfg)
				}
				return ""
			}(),
		}
	})
}

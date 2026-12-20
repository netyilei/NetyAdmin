// runtime.go：run() 生命周期状态与装配步骤（配置/日志→状态平面→模块→传输面）。
// 拆自原 main.go 单体 run()：每步职责单一，组合根字段集中在 runtime 上
// （审计 #49）。
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/bootstrap"
	"github.com/netyilei/netyadmin/internal/kernel/bus"
	"github.com/netyilei/netyadmin/internal/kernel/capability"
	"github.com/netyilei/netyadmin/internal/kernel/config"
	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/log"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/observability"
	"github.com/netyilei/netyadmin/internal/kernel/scheduler"
	"github.com/netyilei/netyadmin/internal/kernel/security/keys"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/kernel/security/ratelimit"
	"github.com/netyilei/netyadmin/internal/kernel/state/cache"
	"github.com/netyilei/netyadmin/internal/kernel/state/coordination"
	"github.com/netyilei/netyadmin/internal/kernel/state/health"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	auditadapters "github.com/netyilei/netyadmin/internal/modules/audit/adapters"
	auditapp "github.com/netyilei/netyadmin/internal/modules/audit/application"
	gwapplication "github.com/netyilei/netyadmin/internal/modules/gw/application"
	"github.com/netyilei/netyadmin/internal/modules/realtime/session"
)

// runtime 持有 run() 期间全部装配组件（关停与路由接线单一持有者）。
type runtime struct {
	configPath string
	addrFlag   string

	cfg              *config.Config
	signingKeys      *keys.SigningKeys
	logMgr           *log.Manager
	logger           *slog.Logger
	capPlan          *capability.Plan
	schedulerEnabled bool
	metrics          *observability.Metrics
	diagnostics      *observability.Registry
	tracingInst      *observability.Tracing
	app              *bootstrap.App
	obsThresholds    map[string]float64

	coord            *coordination.Coordination
	redisOK          bool
	redisStartupFail bool
	cacheStore       *cache.Store
	healthAgg        *health.Aggregator
	busInst          *bus.Bus
	schedInst        *scheduler.Scheduler
	auditSvc         *auditapp.Service

	rlEngine      *ratelimit.Engine
	rlLogin       gin.HandlerFunc
	rlUsersLogin  gin.HandlerFunc
	rlContentRead gin.HandlerFunc
	rlRPC         gin.HandlerFunc
	registry      *module.Registry
	mods          *moduleSet
	transportSrv  *transport.Server
	edgeToken     string
	httpGates     bool
	adminWS       *session.Surface
	gatewayWS     *session.Surface
	clientWS      *session.Surface
	dbPool        *database.Pool
}

// initBase：配置分层 → JWT 密钥 → 日志 → 能力/Profile → 观测（指标/诊断/追踪）。
func (r *runtime) initBase() error {
	cfg, warnings, err := config.Load(config.LoadOptions{Path: r.configPath})
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "config warning:", w)
	}
	signingKeys, err := ensureJWTKeys(cfg)
	if err != nil {
		return fmt.Errorf("keys: %w", err)
	}
	debugTTL, err := time.ParseDuration(cfg.Log.DebugTTL) // 空串=0=不启用
	if cfg.Log.DebugTTL == "" {
		debugTTL = 0
		err = nil
	}
	if err != nil {
		return fmt.Errorf("log: bad debug_ttl %q: %w", cfg.Log.DebugTTL, err)
	}
	logMgr, err := log.New(logOptions(cfg, debugTTL)) // config → log.Options 唯一映射点
	if err != nil {
		return fmt.Errorf("log: %w", err)
	}
	r.logMgr = logMgr
	r.cfg = cfg
	r.signingKeys = signingKeys
	// 默认 slog logger 也在 Manager 管理下（模块外包/脚手架裸 slog.* 调用
	// 经 Manager 出口：级别/脱敏/轮转统一；模块 logger 构造缺失不再漏出）
	slog.SetDefault(logMgr.Logger("app", "app"))
	logger := logMgr.Logger("kernel", "app")
	r.logger = logger

	capPlan, err := capability.Resolve(capability.Options{
		Profile:      cfg.Deployment.Profile,
		Modules:      cfg.Deployment.Modules,
		Capabilities: cfg.Deployment.Capabilities,
	})
	if err != nil {
		logMgr.Close()
		return fmt.Errorf("capability profile invalid: %w", err)
	}
	r.capPlan = capPlan
	r.schedulerEnabled = capPlan.CapabilityEnabled("scheduler.worker")
	logger.Info("capability plan resolved", "mode", capPlan.Mode, "profile", capPlan.Profile,
		"modules", capPlan.Modules, "capabilities", capPlan.SelectedCapabilities())

	obsThresholds, unknownObsAlerts := observability.MergeThresholds(cfg.Observability.Alerts)
	if len(unknownObsAlerts) > 0 {
		logger.Warn("observability.alerts: 未知阈值键（已忽略——键见 docs/rules/observability.md）",
			"keys", unknownObsAlerts)
	}
	r.obsThresholds = obsThresholds
	r.metrics = observability.NewMetrics(cfg.Deployment.NodeID)
	r.diagnostics = observability.NewDiagnostics()
	tracingInst, err := observability.SetupTracing(observability.TracingOptions{
		Enabled:     cfg.Observability.Tracing.Enabled,
		Endpoint:    cfg.Observability.Tracing.Endpoint,
		SampleRatio: cfg.Observability.Tracing.SampleRatio,
		ServiceName: cfg.Observability.Tracing.ServiceName,
	})
	if err != nil {
		logMgr.Close()
		return fmt.Errorf("tracing init: %w", err)
	}
	r.tracingInst = tracingInst
	r.app = bootstrap.New(logger)
	return nil
}

// initState：状态平面（coordination/cache/health/bus/scheduler）+ 限流引擎。
func (r *runtime) initState() error {
	cfg := r.cfg
	logger := r.logger
	metrics := r.metrics

	var coord *coordination.Coordination
	var redisOK bool
	var redisStartupFail bool
	if addr := redisAddr(cfg); addr != "" {
		if cli := coordination.NewRedisClient(addr, cfg.Redis.DB); pingRedis(cli) == nil {
			coord = coordination.New(cli, topologyOf(cfg), coordNamespace(cfg), metrics)
			redisOK = true
		} else {
			logger.Warn("redis 不可达：coordination 原语按策略降级")
			redisStartupFail = true
		}
	}

	// Cache 平面运行面（L1 常开；L2 与 coordination 同源判定）：
	// coord!=nil 接 Redis；coord=nil（single 无 Redis）= L1+loader 直读 DB；
	// multi 缺 Redis 由 db-connect 段 fail-fast 兜底。
	var cacheL2 cache.L2Client
	if coord != nil {
		cacheL2 = cache.NewL2RedisClient(redisAddr(cfg), cfg.Redis.DB)
	}
	var cacheOpts []cache.Option
	if cfg.Cache.L2EncryptKey.IsSet() {
		raw, derr := base64.StdEncoding.DecodeString(cfg.Cache.L2EncryptKey.Value())
		if derr != nil {
			return fmt.Errorf("cache L2 encrypt key base64: %w", derr)
		}
		cacheOpts = append(cacheOpts, cache.WithL2EncryptKey(raw))
	}
	cacheStore, err := cache.New(cacheNamespace(cfg), cacheL2, nil, metrics, cacheOpts...)
	if err != nil {
		return fmt.Errorf("cache init: %w", err)
	}
	healthAgg := health.NewAggregator()
	if coord != nil {
		healthAgg.Register("redis", func(ctx context.Context) error { return pingRedisCoord(ctx, coord) })
	} else if redisStartupFail && cfg.Deployment.Topology == "multi" {
		healthAgg.Register("redis", func(context.Context) error {
			return errors.New("redis unreachable at startup")
		})
	}

	busOpts := bus.Options{
		NodeID:    cfg.Deployment.NodeID,
		Logger:    r.logMgr.Logger("bus", "app"),
		Metrics:   metrics,
		RedisAddr: redisAddr(cfg),
		RedisDB:   cfg.Redis.DB,
		KeyRoot:   cfg.Redis.Prefix,
		Env:       cfg.Server.Env,
	}
	if cfg.Deployment.Topology != "multi" {
		// 单机拓扑：启动期 Redis 未配置或探活失败（coord=nil）统一走本地回退。
		if coord == nil {
			if busOpts.RedisAddr != "" {
				logger.Warn("bus: redis unavailable at startup in single topology; local fallback enabled")
			}
			busOpts.RedisAddr = ""
			busOpts.AllowLocalFallback = true
		}
	}
	busInst, err := bus.New(busOpts)
	if err != nil {
		return fmt.Errorf("bus init: %w", err)
	}

	var schedInst *scheduler.Scheduler
	if r.schedulerEnabled {
		schedInst, err = scheduler.New(scheduler.Options{
			NodeID:  cfg.Deployment.NodeID,
			Logger:  r.logMgr.Logger("scheduler", "app"),
			Metrics: metrics,
			Clock:   primitives.SystemClock{},
			Coord:   coord,
			Tracing: r.tracingInst,
		})
		if err != nil {
			return fmt.Errorf("scheduler init: %w", err)
		}
	}

	r.coord = coord
	r.redisOK = redisOK
	r.redisStartupFail = redisStartupFail
	r.cacheStore = cacheStore
	r.healthAgg = healthAgg
	r.busInst = busInst
	r.schedInst = schedInst

	// 公开端点限流（security.md §5 公开 API 必须限流；策略已登记 state-policies）。
	rlEngine := ratelimit.NewEngine(coord)
	r.rlEngine = rlEngine
	register := func(name string, limit int, window time.Duration) error {
		return rlEngine.Register(ratelimit.Policy{
			Name: name, Dimension: ratelimit.DimensionIP, Limit: limit, Window: window,
		})
	}
	if err := register("api_rule", apiRuleRateLimit, apiRuleRateWindow); err != nil {
		return fmt.Errorf("ratelimit api_rule register: %w", err)
	}
	if err := register("admin_login", loginRateLimit, loginRateWindow); err != nil {
		return fmt.Errorf("ratelimit policy register: %w", err)
	}
	r.rlLogin = transport.RateLimitMiddleware(rlEngine, "admin_login", nil,
		rateLimitAuditCallback(func() *auditapp.Service { return r.auditSvc }))
	if err := register("users_login", loginRateLimit, loginRateWindow); err != nil {
		return fmt.Errorf("ratelimit users_login register: %w", err)
	}
	r.rlUsersLogin = transport.RateLimitMiddleware(rlEngine, "users_login", nil,
		rateLimitAuditCallback(func() *auditapp.Service { return r.auditSvc }))
	if err := register("content_public_read", contentPublicReadLimit, contentPublicReadWindow); err != nil {
		return fmt.Errorf("ratelimit content_public_read register: %w", err)
	}
	r.rlContentRead = transport.RateLimitMiddleware(rlEngine, "content_public_read", nil,
		rateLimitAuditCallback(func() *auditapp.Service { return r.auditSvc }))
	r.rlRPC = transport.RateLimitMiddleware(rlEngine, "api_rule", nil, nil)
	return nil
}

// assemble：模块注册/Build + 能力运行期闭环 + Job 登记 + bootstrap Hooks。
func (r *runtime) assemble() error {
	cfg := r.cfg
	logger := r.logger
	capPlan := r.capPlan

	registry := module.NewRegistry(cfg, r.app)
	r.registry = registry
	if err := registry.Services.Expose("kernel.Cache", r.cacheStore); err != nil {
		return fmt.Errorf("cache face expose: %w", err)
	}
	if err := registry.Services.Expose("kernel.Metrics", r.metrics); err != nil {
		return fmt.Errorf("metrics face expose: %w", err)
	}
	if r.schedulerEnabled {
		if err := registry.Services.Expose("scheduler.Runner", r.schedInst); err != nil {
			return fmt.Errorf("scheduler port expose: %w", err)
		}
	}
	var gwSecretKey []byte
	if gatewayWanted(capPlan) {
		var err error
		gwSecretKey, err = decodeGWKey(cfg)
		if err != nil {
			return fmt.Errorf("gw secret key invalid: %w", err)
		}
	}
	piiKeys, err := decodePIIKeys(cfg)
	if err != nil {
		return fmt.Errorf("pii key invalid: %w", err)
	}
	mods, err := registerModules(logger, r.logMgr, r.busInst, registry,
		cfg, r.signingKeys, redisAddr(cfg), sessionTopology(cfg), gwSecretKey, piiKeys,
		cfg.Redis.Prefix+":"+cfg.Server.Env, r.coord, r.metrics, capPlan)
	if err != nil {
		return fmt.Errorf("module assembly: %w", err)
	}
	r.mods = mods
	buildCtx, buildCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer buildCancel()
	if err := registry.Build(buildCtx); err != nil {
		return fmt.Errorf("module build: %w", err)
	}
	// 能力/Profile 运行期闭环：按实际启动模块校验 provider/依赖与能力端口。
	activeModules := make(map[string]bool, len(registry.Started()))
	for _, name := range registry.Started() {
		activeModules[name] = true
	}
	if err := capPlan.ApplyModuleAvailability(activeModules); err != nil {
		return fmt.Errorf("capability dependency validation: %w", err)
	}
	exposedPorts := make(map[string]bool)
	for _, name := range registry.Services.Snapshot() {
		exposedPorts[name] = true
	}
	if err := capPlan.ValidatePorts(exposedPorts); err != nil {
		return fmt.Errorf("capability port validation: %w", err)
	}
	capPlan.SetOptionalMissing(registry.OptionalMissingDeps())
	if mods.message != nil {
		mods.message.SetDirectory(messageDirectory{registry: registry})
	}
	// 菜单-模块一致性（rbac_menus.module）：启用模块集合=装配事实源。
	mods.rbac.Service().SetModuleFilter(func(name string) bool { return activeModules[name] })

	if r.schedulerEnabled {
		for _, entry := range registry.Jobs.Entries() {
			job, ok := entry.Spec.(scheduler.Job)
			if !ok {
				return fmt.Errorf("module job spec not scheduler.Job (module=%s name=%s)", entry.Module, entry.Name)
			}
			if err := r.schedInst.Register(job); err != nil {
				return fmt.Errorf("module job register (name=%s): %w", entry.Name, err)
			}
		}
	}

	// bus-start 优先级 < db-connect：先 AttachDB（Outbox/DLQ 依赖）再 Start。
	r.app.On(bootstrap.StageAfterBootstrap, "bus-start", hookPrioBusStart, func(ctx context.Context) error {
		return r.busInst.Start(ctx)
	})
	if r.schedulerEnabled {
		r.app.On(bootstrap.StageAfterBootstrap, "scheduler-start", hookPrioSchedulerStart, func(ctx context.Context) error {
			return r.schedInst.Start(ctx)
		})
	}
	// tracing-shutdown 挂 AfterShutdown：span 最后 flush（log-only 不阻断关停）。
	r.app.On(bootstrap.StageAfterShutdown, "tracing-shutdown", hookPrioTracingShutdown, func(ctx context.Context) error {
		if err := r.tracingInst.Shutdown(ctx); err != nil {
			logger.Warn("tracing flush", "err", err)
		}
		return nil
	})

	// AfterBootstrap：DB 连接（BeforeBootstrap 段做配置校验，DB 在此段连接）。
	r.app.On(bootstrap.StageAfterBootstrap, "db-connect", hookPrioDBConnect, func(ctx context.Context) error {
		pool, err := database.New(ctx, database.BuildDSN(cfg.Database), r.metrics,
			database.WithMaxConns(cfg.Database.MaxConns))
		if err != nil {
			return err
		}
		r.dbPool = pool
		if cfg.Deployment.Topology == "multi" {
			if r.coord == nil {
				return errors.New("multi topology requires redis: check config.redis.addr and connectivity")
			}
			r.coord.AttachPG(pool)
		}
		if err := r.busInst.AttachDB(pool); err != nil {
			return err
		}
		if r.schedulerEnabled {
			if err := r.schedInst.AttachDB(pool); err != nil {
				return err
			}
		}
		if err := r.attachModules(pool, ctx); err != nil {
			return err
		}
		r.healthAgg.Register("pg", func(ctx context.Context) error { return pool.Ping(ctx) })
		logger.Info("database connected", "name", cfg.Database.Name)
		return nil
	}, bootstrap.WithTimeout(startupDBHookTimeout))
	return nil
}

// attachModules 遍历已启动模块的 AttachDB 延迟接线面并捕获 auditSvc。
func (r *runtime) attachModules(pool *database.Pool, startCtx context.Context) error {
	for _, name := range r.registry.Started() {
		m, ok := r.registry.Module(name)
		if !ok {
			continue
		}
		if a, ok := m.(interface {
			AttachDB(pool *database.Pool, startCtx context.Context) error
		}); ok {
			if err := a.AttachDB(pool, startCtx); err != nil {
				return fmt.Errorf("module %s attach db: %w", name, err)
			}
			r.logger.Info("module db attached", "module", name)
		}
	}
	if v, err := module.ResolveAs[*auditapp.Service](r.registry.Services, "audit.Service"); err == nil {
		r.auditSvc = v // 关停排空用（audit 唯一持有者）
	} else {
		r.logger.Warn("audit service not exposed", "err", err)
	}
	return nil
}

// mountTransportAndRoutes：传输面/ops/clientapi + 配置消费 + 各接入面 bootstrap hooks。
func (r *runtime) mountTransportAndRoutes() error {
	cfg := r.cfg
	mods := r.mods
	registry := r.registry

	transportSrv, err := transport.New(
		// config → transport.Options 唯一映射点（含 TrustedProxies 反代信任面）。
		transportOptions(cfg, addrOf(cfg.Server.HTTPPort, r.addrFlag), r.app.Registry(),
			r.tracingInst, r.coord, r.logMgr.Logger("transport", "access")),
		r.logMgr.Logger("transport", "app"),
		r.metrics,
		func(ctx context.Context) (bool, map[string]string) { return r.healthAgg.Ready(ctx) },
	)
	if err != nil {
		return fmt.Errorf("transport init: %w", err)
	}
	r.transportSrv = transportSrv

	role := cfg.Deployment.Role
	if mods.gw != nil {
		r.edgeToken, err = newEdgeInternalToken()
		if err != nil {
			return fmt.Errorf("edge internal token generate: %w", err)
		}
	}

	if r.capPlan.ModuleEnabled("ops") {
		// ops 面鉴权需要 identity AttachDB 后的 verifier——放 AfterBootstrap
		// （db-connect 优先级 10 之后），避免启动期 eager 取 verifier 失败。
		r.app.On(bootstrap.StageAfterBootstrap, "ops-routes", 9, r.mountOpsRoutes)
	}
	if mountClientGate(role) && r.capPlan.ModuleEnabled("clientapi") {
		if mods.gw == nil || !mods.gw.EdgeEnabled() {
			return errors.New("clientapi requires gateway runtime capability (gateway.control/observe/quota/gateway.ws)")
		}
		accessCtl := mods.gw.AccessControlMiddleware(r.coord, gwapplication.AppKeyFrontendApp, r.edgeToken)
		wsClient, err := registerClientAPI(transportSrv, registry, mods.realtime, r.logMgr, r.metrics, accessCtl)
		if err != nil {
			return fmt.Errorf("clientapi routes: %w", err)
		}
		if wsClient != nil {
			r.clientWS = wsClient
		}
		registrar, rerr := module.ResolveAs[gin.IRouter](registry.Services, "clientapi.RouteRegistrar")
		if rerr != nil {
			return fmt.Errorf("route registrar missing: %w", rerr)
		}
		if rerr := wireClientModuleRoutes(registrar, mods.users, mods.message, mods.storage, mods.content,
			wsClient, r.rlUsersLogin, r.rlContentRead); rerr != nil {
			return fmt.Errorf("client module routes: %w", rerr)
		}
	}
	wireConfigHotReload(mods.configcenter.Watcher(), r.logMgr)
	if mods.message != nil && mods.message.SendEnabled() {
		wireMessageSMTPConfig(mods.configcenter.Watcher(), mods.message, cfg, r.logMgr)
	}
	if r.schedulerEnabled {
		wireTaskcenterPause(mods.configcenter.Watcher(), r.schedInst, r.logMgr)
	}

	r.httpGates = mountHTTPGates(role) && r.capPlan.ModuleEnabled("adminapi")

	// adminapi 门组装（链由 cmd 组合根持有——组级操作审计 / authn / 幂等）。
	r.app.On(bootstrap.StageAfterBootstrap, "adminapi-routes", 9, r.mountAdminRoutes)
	// 诊断面（RBAC admin.system.diagnostics；role 无关——core 角色保留运维诊断面）。
	r.app.On(bootstrap.StageAfterBootstrap, "diagnostics-routes", 8, r.mountDiagnosticsRoutes)
	// 内部 RPC 宿主（/internal/v1/rpc 同 engine 路径隔离；白名单 fail-closed）。
	r.app.On(bootstrap.StageAfterBootstrap, "rpc-host", 7, r.mountRPCHost)
	r.app.On(bootstrap.StageAfterBootstrap, "audit-login-subscribe", 8, func(ctx context.Context) error {
		return auditadapters.SubscribeLoginAudit(r.busInst, mods.audit.Service())
	})
	r.registerDiagnosticsData()
	return nil
}

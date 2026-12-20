// access.go：接入面接线（cmd 组合根，下游一般不改）——ops 面（pprof）/clientapi
// 门面（RouteRegistrar）/网关边缘分派+真转发/WS 三面 + configcenter 热更消费。
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/netyilei/netyadmin/internal/kernel/config"
	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/log"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/observability"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	ckeys "github.com/netyilei/netyadmin/internal/modules/configcenter/api/keys"
	ccapplication "github.com/netyilei/netyadmin/internal/modules/configcenter/application"
	"github.com/netyilei/netyadmin/internal/modules/content"
	"github.com/netyilei/netyadmin/internal/modules/gw/application"
	gwdomain "github.com/netyilei/netyadmin/internal/modules/gw/domain"
	"github.com/netyilei/netyadmin/internal/modules/message"
	"github.com/netyilei/netyadmin/internal/modules/realtime"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api/channels"
	"github.com/netyilei/netyadmin/internal/modules/realtime/api/protocol"
	"github.com/netyilei/netyadmin/internal/modules/realtime/session"
	"github.com/netyilei/netyadmin/internal/modules/storage"
	"github.com/netyilei/netyadmin/internal/modules/users"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/http/pprof"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"
)

// —— ops 面 + clientapi 门面 + configcenter 热更消费 ——
// ops 接入面 + clientapi 门面 + configcenter 热更消费接线。
// ① OPS-01：/debug/pprof 挂载（config.server.ops_pprof 开关——默认关，生产
// fail-closed；/health 与 /metrics 不受开关影响——LB 探针面已交付）。
// ②：clientapi 门面（/client/v1 版本组 + echo typed 演示端点）+
// RouteRegistrar 扩展点（users 经 Registry Resolve 拿组自注册——：
// 路由注册权由业务模块自持；本文件是 cmd 组合根，import 业务模块仅用于组合
// 接线（门函数不依赖模块内部实现，不违反模块互禁 §2））。
// ③ 热更消费：configcenter Watcher OnChange → log 模块/类型级别映射
// （group=log 键 log:module.<name>/log:type.<typ>，值=级别或 "reset"——
// log.Manager 动态 API 已有；全局级别热更需 kernel 新 API，随消费方）。

// mountHTTPGates 是 role→HTTP 门判定（main.go ⑧.55 与
// role_test 共用——G1-06 单点）。
func mountHTTPGates(role string) bool {
	return role == "all" || role == "admin"
}

// mountClientGate 是 role→client 门判定（仅 all——C 端面随 admin 角色承载
// 与否在定；Spec：role_test 同义反复根修=判定单点化）。
func mountClientGate(role string) bool {
	return role == "all"
}

// WS 握手端点精确路径（transport.AllowWSUpgrade 豁免白名单——仅这些路径上的
// Upgrade 请求才豁免超时/指标/访问日志；审计 #33）。
const (
	adminWSUpgradePath   = "/admin/v1/ws"
	clientWSUpgradePath  = "/client/v1/ws"
	gatewayWSUpgradePath = "/gateway/v1/ws"
)

// registerOpsRoutes 挂载 ops 面（OPS-01：pprof 开关面）。非 prod 显式开启时挂
// JWT authn + RBAC（复用诊断权限三元组——pprof 属运维诊断面，不新增权限码；
// prod 由 config.normalize 强制 OpsPprof=false）。
func registerOpsRoutes(srv *transport.Server, cfg *config.Config, authnMW gin.HandlerFunc,
	authorizer authz.Authorizer, onDeny func(*gin.Context, authn.Principal, string, string)) error {
	if !cfg.Server.OpsPprof {
		return nil
	}
	deny := func(c *gin.Context) {
		p := transport.PrincipalFrom(c)
		d := authz.Decision{Allowed: false, Reason: authz.ReasonNotWired}
		if authorizer != nil {
			var err error
			d, err = authorizer.Authorize(c.Request.Context(), p, diagPermResource, diagPermRead)
			if err != nil {
				d = authz.Decision{Allowed: false, Reason: authz.ReasonSystemError}
			}
		}
		if !d.Allowed {
			if onDeny != nil {
				onDeny(c, p, diagPermRead, d.Reason)
			}
			transport.Fail(c, errorx.New(errorx.CodePermissionDenied))
			c.Abort()
			return
		}
		c.Next()
	}
	dbg := srv.Group("/debug/pprof", authnMW, deny)
	dbg.GET("/", gin.WrapF(pprof.Index))
	dbg.GET("/cmdline", gin.WrapF(pprof.Cmdline))
	dbg.GET("/profile", gin.WrapF(pprof.Profile))
	dbg.GET("/symbol", gin.WrapF(pprof.Symbol))
	dbg.POST("/trace", gin.WrapF(pprof.Trace))
	// allocs/block/goroutine/heap/mutex/threadcreate 经标准 handler 前缀路由
	dbg.GET("/:name", gin.WrapH(http.HandlerFunc(pprof.Index)))
	return nil
}

// registerClientAPI 组装 clientapi 门面（RouteRegistrar 扩展点；
// client WS surface——ticket 签发面 fail-closed：client AuthN=User JWT
// Provider 随 US-01 接线（移交），接线前 POST /ws/tickets 恒 401、
// upgrade 无可用 ticket 恒 403——面存在而凭证面缺席=fail-closed 语义）。
// echo 是 typed 端点演示（链：request_id/tracing/信封全走 transport 管线）；
// users 自注册：Resolve("clientapi.RouteRegistrar") 拿 /client/v1 组开子组——
// clientapi 门不 import 业务模块。
// accessCtl=面级访问控制（——frontend-app 应用行 IP 组集判定+应用 quota
// 滑窗，authn 之前 IP 层最先判定； 根修：挂 root 组覆盖全部 client
// 路由——此前在 main 另建同路径组被丢弃，配置对流量零效力）；nil=不挂。
// 返回 surface 供生命周期管理（Start/Stop——nil=realtime disabled）。
func registerClientAPI(srv *transport.Server, registry *module.Registry,
	realtimeMod *realtime.Module, logMgr *log.Manager, metrics *observability.Metrics,
	accessCtl gin.HandlerFunc) (*session.Surface, error) {

	root := srv.Group("/client/v1")
	if accessCtl != nil {
		root.Use(accessCtl)
	}
	root.GET("/echo", echoHandler)
	// RouteRegistrar 先 Expose（users 自注册依赖——disabled 路径也要有）
	if err := registry.Services.Expose("clientapi.RouteRegistrar", root); err != nil {
		return nil, err
	}
	if realtimeMod != nil && realtimeMod.CoreEnabled() && realtimeMod.Cfg().Enabled && realtimeMod.Tickets() != nil {
		wsClient, err := newClientWSSurface(realtimeMod, logMgr, metrics)
		if err != nil {
			return nil, fmt.Errorf("clientapi: ws surface: %w", err)
		}
		wsClient.Start(context.WithoutCancel(context.Background()))
		wsClient.MountUpgrade(root)
		srv.AllowWSUpgrade(clientWSUpgradePath)
		// ticket 签发面由 users authed 组挂载（激活——main 接线）
		return wsClient, nil
	}
	return nil, nil
}

// echoHandler 回显请求元数据（演示端点； 管线全链验证面）。
func echoHandler(c *gin.Context) {
	transport.OK(c, gin.H{
		"method":     c.Request.Method,
		"path":       c.FullPath(),
		"request_id": c.GetString("request_id"),
		"route":      "clientapi.echo",
	})
}

// decodeGWKey 解码 gw App secret 加密钥（Secret base64 → 32 字节； fail-closed——
// 缺失/非法=启动失败，secret 加密面不可用不得静默降级明文存储）。
func decodeGWKey(cfg *config.Config) ([]byte, error) {
	if !cfg.GW.SecretKey.IsSet() {
		return nil, errors.New("gw: secret key not set (NETYADMIN_GW_SECRET_KEY)")
	}
	raw, err := base64.StdEncoding.DecodeString(cfg.GW.SecretKey.Value())
	if err != nil {
		return nil, fmt.Errorf("gw: secret key base64: %w", err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("gw: secret key must decode to 32 bytes, got %d", len(raw))
	}
	return raw, nil
}

// decodePIIKeys 解码 PII 主密钥并派生子钥（NETYADMIN_PII_KEY base64 → 32 字节
// → Enc/Idx 子钥；缺失/非法=返回错误——identity/users 启动 fail-closed）。
func decodePIIKeys(cfg *config.Config) (*primitives.PIIKeys, error) {
	if !cfg.PII.SecretKey.IsSet() {
		return nil, errors.New("pii: key not set (NETYADMIN_PII_KEY)")
	}
	raw, err := base64.StdEncoding.DecodeString(cfg.PII.SecretKey.Value())
	if err != nil {
		return nil, fmt.Errorf("pii: key base64: %w", err)
	}
	keys, err := primitives.DerivePIIKeys(raw)
	if err != nil {
		return nil, fmt.Errorf("pii: key: %w", err)
	}
	return keys, nil
}

// wireConfigHotReload 接线 configcenter 热更消费（首个真实消费者——log 级别）。
// 键契约：group=log；key=module:<name> / type:<typ>（keys.SnapshotKey/
// ParseLogKey 唯一封装）；值=debug|info|warn|error|reset。键被删除（不在最新
// 快照中）→ 自动以 reset 回退级别（否则删配置后旧覆盖永久滞留）。
func wireConfigHotReload(w *ccapplication.Watcher, logMgr *log.Manager) {
	apply := func(kind, name, value string) {
		var err error
		switch kind {
		case "module":
			err = logMgr.SetModuleLevel(name, value)
		case "type":
			err = logMgr.SetTypeLevel(name, value)
		default:
			return
		}
		if err != nil {
			logMgr.Logger("configcenter", "app").Warn("config hot reload skip",
				"key", ckeys.SnapshotKey(ckeys.GroupLog, kind+":"+name), "value", value, "err", err)
		}
	}
	applied := map[string]struct{}{} // 上次生效的日志热更键（删除检测）
	w.OnChange(func() {
		current := map[string]struct{}{}
		for skey, cfg := range w.Snapshot() {
			if cfg.GroupName != ckeys.GroupLog {
				continue
			}
			kind, name, ok := ckeys.ParseLogKey(skey)
			if !ok {
				continue
			}
			current[skey] = struct{}{}
			apply(kind, name, cfg.ConfigValue)
		}
		for skey := range applied {
			if _, still := current[skey]; still {
				continue
			}
			if kind, name, ok := ckeys.ParseLogKey(skey); ok {
				apply(kind, name, "reset") // 键已删除：回退默认级别
			}
		}
		applied = current
	})
}

// wireClientModuleRoutes 挂 client 业务模块路由（US-01 开关门单点；
// 「US-01 开关 e2e 断言」的可测面）。
//
// usersMod==nil（users.enabled=false）→ 零注册：/client/v1/users/* 与依赖 users
// 鉴权面的站内信/存储 client 路由整体缺席（404 统一信封由 transport NoRoute
// 承载——D9 组合死区防呆）。users 启用时：users 自注册 authed 子组，ws ticket/
// 站内信/存储挂同一组（realtime 关闭仅跳过 ticket 面，业务路由不受连带）。
func wireClientModuleRoutes(registrar gin.IRouter, usersMod *users.Module,
	messageMod *message.Module, storageMod *storage.Module, contentMod *content.Module,
	wsClient *session.Surface, rlUsers, rlContent gin.HandlerFunc) error {
	// 内容公开只读面不依赖 users 鉴权：先于 usersMod 判空注册（users 关闭仍可读）。
	if contentMod != nil {
		contentMod.RegisterClientRoutes(registrar, rlContent)
	}
	if usersMod == nil {
		return nil
	}
	authed, err := usersMod.RegisterClientRoutes(registrar, rlUsers)
	if err != nil {
		return fmt.Errorf("users client routes: %w", err)
	}
	if wsClient != nil {
		wsClient.MountTicket(authed)
	}
	if messageMod != nil {
		messageMod.RegisterClientInboxRoutes(authed)
		messageMod.RegisterCenterClientRoutes(authed)
	}
	if storageMod != nil {
		storageMod.RegisterClientRoutes(authed)
	}
	return nil
}

// —— WS 三面接线 ——
// WS 面接线（cmd 组合根——与审计中间件同惯例：组合根
// 直调模块 Service/端口不违反模块互禁 §2）。三端 surface 机制在 realtime/session；
// surface 特化（ChannelAuthorizer）与连接级审计 hooks 在此桥接。

// newAdminWSSurface 构造 admin 面 WS（频道授权=rbac 权限码；审计 #49 收拢）。
func newAdminWSSurface(realtimeMod *realtime.Module, cfg *config.Config, authzInst authz.Authorizer,
	logMgr *log.Manager, metrics *observability.Metrics, logger *slog.Logger) (*session.Surface, error) {
	return realtimeMod.Surface(session.SurfaceOptions{
		Name:           "admin",
		OriginPatterns: cfg.Realtime.AdminOrigins, // §1 Origin 白名单（前端接入前空）
		Auth:           adminChannelAuthorizer{authz: authzInst},
		Hooks:          wsAuditHooks{log: logMgr},
		Metrics:        metrics,
		Logger:         logger,
		RequireHTTPS:   cfg.Realtime.RequireHTTPS, // 默认 false；prod 由 config.normalize 强制 true
	})
}

// newGatewayWSSurface 构造网关门面 WS（应用频道授权 + 当前态快照 ticket 复核）。
func newGatewayWSSurface(realtimeMod *realtime.Module, cfg *config.Config, gwSvc *application.Service,
	logMgr *log.Manager, metrics *observability.Metrics, logger *slog.Logger) (*session.Surface, error) {
	return realtimeMod.Surface(session.SurfaceOptions{
		Name:         "gateway",
		Auth:         gwChannelAuthorizer{apps: gwSvc},
		Hooks:        wsAuditHooks{log: logMgr},
		Metrics:      metrics,
		Logger:       logger,
		RequireHTTPS: cfg.Realtime.RequireHTTPS, // 同 admin 面（prod 强制 true）
		TicketCheck:  gatewayTicketCheck(gwSvc),
	})
}

// newClientWSSurface 构造 client 面 WS（浏览器 H5/webview Origin 白名单 +
// 用户 JWT 频道授权）。
func newClientWSSurface(realtimeMod *realtime.Module, logMgr *log.Manager,
	metrics *observability.Metrics) (*session.Surface, error) {
	return realtimeMod.Surface(session.SurfaceOptions{
		Name:           "client",
		OriginPatterns: realtimeMod.Cfg().ClientOrigins,
		Auth:           clientChannelAuthorizer{},
		Hooks:          wsAuditHooks{log: logMgr},
		Metrics:        metrics,
		Logger:         logMgr.Logger("realtime", "app"),
		RequireHTTPS:   realtimeMod.Cfg().RequireHTTPS,
	})
}

// adminChannelAuthorizer 桥 rbac.Authorizer（ws-protocol §2 admin 行）：
// admin:<id> 私有频道仅本人；topic:<name> 权限码 ws:channel:<name>（rbac 判定
// 链 Casbin role_apis×apis——策略变更 reload 即生效）；user:/app: 非本面拒绝。
type adminChannelAuthorizer struct{ authz authz.Authorizer }

// Authorize 实现 session.ChannelAuthorizer（订阅/投递/发布同权限码——V1 不细分
// 频道读写权限；系统错误 fail-closed 拒绝——authz 中间件同语义）。
func (a adminChannelAuthorizer) Authorize(ctx context.Context, p authn.Principal, channel string, action session.Action) error {
	kind, subject := channels.Classify(channel)
	switch kind {
	case channels.KindAdmin:
		if subject == p.ID {
			return nil
		}
		return session.ErrChannelDenied
	case channels.KindTopic:
		d, err := a.authz.Authorize(ctx, p, "ws:channel:"+subject, string(action))
		if err != nil {
			return session.ErrChannelDenied // Authorize 故障=拒绝（fail-closed）
		}
		if d.Allowed {
			return nil
		}
		return session.ErrChannelDenied
	default:
		return session.ErrChannelDenied
	}
}

// gwChannelAuthorizer 桥 App 当前快照（ws-protocol §2 gateway 行：Scope→频道模式
// 匹配）：仅 app:<AppKey>:<name> 且 AppKey=Principal 本体；按**当前**应用判定快照
// 复核（应用存在且启用 + 停用组授权不生效 + name 匹配 ws.channel.<pattern>）——
// 授权/ticket 签发时的旧 Scopes 不作数（停用/改授权后订阅/发布/投递立即拒绝）。
type gwChannelAuthorizer struct{ apps *application.Service }

// Authorize 实现 session.ChannelAuthorizer。
func (a gwChannelAuthorizer) Authorize(ctx context.Context, p authn.Principal, channel string, _ session.Action) error {
	if p.Type != authn.PrincipalApp {
		return session.ErrChannelDenied
	}
	scopes, err := gwAppWSScopes(ctx, a.apps, p.ID)
	if err != nil || !gwWSChannelAllowed(p.ID, channel, scopes) {
		return session.ErrChannelDenied
	}
	return nil
}

// gwAppWSScopes 按 AppKey（edge HMAC Principal.ID）取当前启用组 scopes；
// 应用不存在/已停用/快照不可用一律返回错误（fail-closed）。
func gwAppWSScopes(ctx context.Context, svc *application.Service, appKey string) ([]string, error) {
	if svc == nil {
		return nil, errors.New("gateway app service not wired")
	}
	app, scopes, err := svc.AppAuthSnapshot(ctx, appKey)
	if err != nil {
		return nil, err
	}
	if app.Status != gwdomain.StatusEnabled {
		return nil, errors.New("gateway app disabled")
	}
	return scopes, nil
}

// gwWSChannelAllowed 判定 scopes（启用组）是否允许该频道：仅 app:<AppKey>:<name>，
// name 匹配 ws.channel.<pattern>（glob，* 通配段——path.Match 语义）。
func gwWSChannelAllowed(appKey, channel string, scopes []string) bool {
	kind, subject := channels.Classify(channel)
	if kind != channels.KindApp || subject != appKey {
		return false // user:/admin:/他人 app 频道一律拒绝
	}
	name := strings.TrimPrefix(channel, channels.App(appKey, ""))
	for _, sc := range scopes {
		if pattern, ok := strings.CutPrefix(sc, "ws.channel."); ok {
			if matched, err := path.Match(pattern, name); err == nil && matched {
				return true
			}
		}
	}
	return false
}

// gwAppHasWSScope 判定应用当前是否持至少一个启用组 ws.channel.* scope（网关
// WS ticket 签发前置——无 WS 频道授权的应用不得换票）。
func gwAppHasWSScope(scopes []string) bool {
	for _, sc := range scopes {
		if strings.HasPrefix(sc, "ws.channel.") {
			return true
		}
	}
	return false
}

// gatewayTicketCheck 是 gateway 面 ticket 前置复核（升级阶段）：ticket 消费后按
// 当前快照复核应用仍启用且仍持 ws.channel.* scope——停用/删除后旧 ticket 失效。
func gatewayTicketCheck(svc *application.Service) func(context.Context, authn.Principal) error {
	return func(ctx context.Context, p authn.Principal) error {
		if p.Type != authn.PrincipalApp {
			return errors.New("not app principal")
		}
		scopes, err := gwAppWSScopes(ctx, svc, p.ID)
		if err != nil || !gwAppHasWSScope(scopes) {
			return errors.New("app ws access revoked")
		}
		return nil
	}
}

// kickRevokedGatewayAppConns 按当前判定快照复核网关门面应用连接：应用已删/
// 停用/不再覆盖已订阅频道的连接以 4007 断开（快照重载后调用——含跨节点广播
// 引起的各节点重载；4007 生产者）。
func kickRevokedGatewayAppConns(surface *session.Surface, svc *application.Service) int {
	if surface == nil || svc == nil {
		return 0
	}
	return surface.RevokeIf(protocol.CloseSessionRevoked, "app revoked", func(p authn.Principal, chans []string) bool {
		if p.Type != authn.PrincipalApp {
			return false
		}
		scopes, err := gwAppWSScopes(context.Background(), svc, p.ID)
		if err != nil {
			return true // 应用已删/停用/快照不可用 → fail-closed 断开
		}
		for _, ch := range chans {
			if !gwWSChannelAllowed(p.ID, ch, scopes) {
				return true
			}
		}
		return false
	})
}

// wsAuditHooks 桥 log.Manager（2026-11-19：WS 访问流水全文件化
// 不进 DB——logs/<date>/realtime_access.log（connect/disconnect 流水）+
// realtime_security.log（异常关闭——ws-protocol §10 安全记录面））。
type wsAuditHooks struct {
	log *log.Manager
}

// OnConnect 实现 session.Hooks。
func (h wsAuditHooks) OnConnect(_ context.Context, surface string, p authn.Principal, connID, ip string) {
	h.log.Logger("realtime", "access").Info("ws.connect",
		"surface", surface, "actor_type", string(p.Type), "actor_id", p.ID,
		"conn_id", connID, "ip", ip)
}

// OnDisconnect 实现 session.Hooks（code 非正常关闭（≠1000/1001）→ security
// 文件——ws-protocol §10「异常关闭计入安全记录」）。
func (h wsAuditHooks) OnDisconnect(_ context.Context, surface string, p authn.Principal,
	connID, ip string, code int, _ string, chans []string) {
	attrs := []any{
		"surface", surface, "actor_type", string(p.Type), "actor_id", p.ID,
		"conn_id", connID, "ip", ip, "close_code", code,
	}
	if len(chans) > 0 {
		attrs = append(attrs, "channels", chans)
	}
	if code != protocol.CloseNormal && code != protocol.CloseGoingAway {
		h.log.Logger("realtime", "security").Warn("ws.abnormal_close", attrs...)
		return
	}
	h.log.Logger("realtime", "access").Info("ws.disconnect", attrs...)
}

// clientChannelAuthorizer 桥 client 面 ACL（ws-protocol §2 client 行）：
// user:<id> 私有频道仅本人；topic 公开白名单/app:/admin: 非本面拒绝——
// 公开频道白名单随 users 消费者（G1-15 无消费者不建）。
type clientChannelAuthorizer struct{}

// Authorize 实现 session.ChannelAuthorizer。
func (clientChannelAuthorizer) Authorize(_ context.Context, p authn.Principal, channel string, _ session.Action) error {
	kind, subject := channels.Classify(channel)
	if kind == channels.KindUser && subject == p.ID && p.ID != "" {
		return nil
	}
	return session.ErrChannelDenied
}

// forwardTarget 从监听地址推导自环转发目标（P2-H：--addr 绑具体网卡时
// 127.0.0.1 未必监听——转发全 503）：
//   - 通配监听（空 host / 0.0.0.0 /）= 全接口含环回 → 127.0.0.1:port；
//   - 具体 IP/主机名（--addr 绑定自身）→ 原样使用（本机网卡可达，环回未必）；
//   - 解析失败（无端口）→ 回退 127.0.0.1:httpPort。
func forwardTarget(bind string, httpPort int) string {
	host, port, err := net.SplitHostPort(bind)
	if err != nil || port == "" {
		return fmt.Sprintf("127.0.0.1:%d", httpPort)
	}
	if host == "" {
		return net.JoinHostPort("127.0.0.1", port)
	}
	if ip, perr := netip.ParseAddr(host); perr == nil && ip.IsUnspecified() {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return net.JoinHostPort(host, port)
}

// newEdgeInternalToken 生成网关自环内部令牌（32 字节随机，进程内仅分派器与
// 内层 accessCtl 共享；外部同名头无法伪造）。
func newEdgeInternalToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("edge internal token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// gatewayForwarder 是业务转发面：
// 进程内反代（httputil.ReverseProxy → forwardTarget(bind)，自环同进程监听）。
// 选型=反代而非 gin engine 重入（ServeHTTP 直调），理由：
//  1. engine 重入=全引擎中间件链二次执行：request_id 重生成（内外两层追溯
//     断裂）、访问日志/指标/TR-05 hooks 各记两次、嵌套 timeout——审计与可
//     观测语义失真（优先级序：正确性 > 性能）。反代内层=真实 HTTP 请求，
//     clientapi 全管线（authn/幂等/审计/访问日志）恰好执行一次。
//  2. 单一 request_id 闭环：分派器注入 X-Request-ID → 内层 mwRequestID
//     「上游已生成→保留」→ 业务信封 request_id=网关层 ID 全链一致。
//  3. 零跨模块 import（转发走 HTTP 面——模块互禁 §2；禁 import users/message
//     内部）。
//
// 自环开销=一次同机 HTTP 往返（默认环回；--addr 绑具体网卡时走该网卡——edge
// 每请求已有 nonce/quota Redis IO，量级不敏感）；防自环：分派器拒绝 inner path
// /gateway/ 前缀（fail-closed）。
type gatewayForwarder struct {
	proxy *httputil.ReverseProxy
}

// newGatewayForwarder 构造自环反代（bind=实际监听地址——addrOf 产物；
// httpPort=cfg.Server.HTTPPort 回退位；目标推导见 forwardTarget）。
func newGatewayForwarder(bind string, httpPort int) *gatewayForwarder {
	rp := httputil.NewSingleHostReverseProxy(
		&url.URL{Scheme: "http", Host: forwardTarget(bind, httpPort)})
	// 自环失败（进程关闭/重启窗口）→ 503 信封（edge fail-closed 同惯例；
	// transport.Fail 面向 gin.Context——ErrorHandler 只有 http.ResponseWriter，
	// 信封手工渲染与 errorx 序列化同构）
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		e := errorx.New(errorx.CodeUnavailable, "reason", "dispatch upstream unavailable")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(e.HTTPStatus())
		_ = json.NewEncoder(w).Encode(
			errorx.NewErrorEnvelope(e, r.Header.Get("X-Request-ID"), ""))
	}
	return &gatewayForwarder{proxy: rp}
}

// gatewayDispatcher 是 /gateway/v1 单一分派器（安-F9 根修：catch-all 收进
// 分派器，组内不再被 gin 通配冲突阻塞；WS/平台端点/业务 API 同器路由——
// tickets 走 HMAC 管线（AppKey+HMAC——ws-protocol §1），upgrade 免 HMAC
// （ticket 即一次性凭证），业务 API 走全管线+scope 白名单+真转发）。
// 统计：defer 统一收尾（拒绝分支也入统计）；path 标签用登记模板路径
// （APIGate 写入 gw_api_path——低基数防高基数路径撑爆聚合），未匹配="-",
// 平台端点用 /gateway/v1/ws(/tickets)；biz_code 入统计（审计 #21）。
func gatewayDispatcher(edgeAuth, apiGate gin.HandlerFunc, gwWS *session.Surface,
	gwSvc *application.Service, gwStats *application.StatsService, fwd *gatewayForwarder, edgeToken string) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		pathName, method := c.Param("path"), c.Request.Method
		defer func() {
			if gwStats == nil {
				return
			}
			label := c.GetString("gw_api_path")
			if label == "" {
				switch {
				case method == http.MethodGet && pathName == "/ws":
					label = "/gateway/v1/ws"
				case method == http.MethodPost && pathName == "/ws/tickets":
					label = "/gateway/v1/ws/tickets"
				default:
					label = "-"
				}
			}
			gwStats.Record(application.StatsEntry{
				AppID: transport.PrincipalFrom(c).ID, APIID: c.GetString("gw_api_id"),
				Method: method, Path: label,
				StatusCode: c.Writer.Status(), BizCode: c.GetString("biz_code"),
				LatencyMS: time.Since(start).Milliseconds(),
				ClientIP:  c.ClientIP(), RequestID: c.GetString("request_id"),
			})
		}()
		switch {
		case method == http.MethodGet && pathName == "/ws":
			if gwWS == nil {
				transport.Fail(c, errorx.New(errorx.CodeUnavailable)) // realtime disabled=WS fail-closed
				return
			}
			gwWS.UpgradeHandler()(c)
		case method == http.MethodPost && pathName == "/ws/tickets":
			if gwWS == nil {
				transport.Fail(c, errorx.New(errorx.CodeUnavailable))
				return
			}
			edgeAuth(c)
			if c.IsAborted() {
				return
			}
			// 签 ticket 前置：应用当前持至少一个启用组 ws.channel.* scope（停用组
			// 授权不进判定面——快照已按启用组过滤）。
			scopes, serr := gwAppWSScopes(c.Request.Context(), gwSvc, transport.PrincipalFrom(c).ID)
			if serr != nil || !gwAppHasWSScope(scopes) {
				transport.Fail(c, errorx.New(errorx.CodeGatewayChannelDenied, "reason", "no enabled ws.channel scope"))
				return
			}
			gwWS.TicketHandler()(c)
		default:
			edgeAuth(c)
			if c.IsAborted() {
				return
			}
			// 真转发：HMAC 契约=客户端所见
			// 完整网关 path（edge.go buildCredential 读 URL.Path——重写必须在
			// edgeAuth 之后、apiGate 之前）；gw_apis 登记与转发目标=inner path
			// 原样（/gateway/v1/client/v1/echo → /client/v1/echo——12753 种子
			// 登记形态）。path.Clean 归一（含 ../ 穿越防御）。
			inner := path.Clean("/" + pathName)
			if inner == "/gateway" || strings.HasPrefix(inner, "/gateway/") {
				// 防自环 fail-closed：/gateway/* 不得再入网关（反代目标=本进程）
				transport.Fail(c, errorx.New(errorx.CodeGatewayAPINotRegistered,
					"reason", "gateway prefix not dispatchable"))
				return
			}
			c.Request.URL.Path = inner
			c.Request.URL.RawPath = ""
			apiGate(c)
			if c.IsAborted() {
				return
			}
			// App 身份注入（下游 client 路由可感知调用方应用——覆盖客户端自报
			// 值=edge 验证过的 appKey 本体）+ request_id 传播（内层 mwRequestID
			// 保留上游值——全链单一追溯 ID）。body 保留（edge 已重挂 NopCloser）、
			// method/query/其余头原样（ReverseProxy 语义）。注：外层访问流水按
			// 重写后 path 记录（mwAccessLog 完成时读 URL.Path；kernel/transport
			// 不可触碰——网关入口 path 以 gw_stats 流水 path 字段承载）。
			if p := transport.PrincipalFrom(c); p.ID != "" {
				c.Request.Header.Set("X-NA-App-Id", p.ID)
			}
			if rid := c.GetString("request_id"); rid != "" {
				c.Request.Header.Set("X-Request-ID", rid)
			}
			if fwd == nil {
				transport.Fail(c, errorx.New(errorx.CodeUnavailable, "reason", "dispatch not wired")) // 组合根必构造——防御面
				return
			}
			// 内部标记（P1-A）：内层 /client/v1 accessCtl 跳过面级重复判定——
			// 令牌为本进程随机密钥，外部无法伪造（application.EdgePassedHeader 注释）。
			c.Request.Header.Set(application.EdgePassedHeader, edgeToken)
			fwd.proxy.ServeHTTP(c.Writer, c.Request)
		}
	}
}

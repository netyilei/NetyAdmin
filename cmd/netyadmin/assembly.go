// assembly.go：装配清单与接线面单一入口——模块实例注册/审计中间件/
// 各接入面路由构造入口。下游新增模块：实现 kernel/module 契约后在 registerModules
// 追加一行实例（两处装配语义见 docs/guide/tutorial-first-module.md Step 7）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/netyilei/netyadmin/internal/kernel/binding"
	"github.com/netyilei/netyadmin/internal/kernel/bus"
	"github.com/netyilei/netyadmin/internal/kernel/capability"
	"github.com/netyilei/netyadmin/internal/kernel/config"
	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	klog "github.com/netyilei/netyadmin/internal/kernel/log"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/observability"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/security/keys"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/kernel/state/coordination"
	"github.com/netyilei/netyadmin/internal/kernel/state/session"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	"github.com/netyilei/netyadmin/internal/modules/audit"
	auditapp "github.com/netyilei/netyadmin/internal/modules/audit/application"
	auditdomain "github.com/netyilei/netyadmin/internal/modules/audit/domain"
	"github.com/netyilei/netyadmin/internal/modules/configcenter"
	"github.com/netyilei/netyadmin/internal/modules/content"
	"github.com/netyilei/netyadmin/internal/modules/gw"
	"github.com/netyilei/netyadmin/internal/modules/identity"
	identityapplication "github.com/netyilei/netyadmin/internal/modules/identity/application"
	identitydomain "github.com/netyilei/netyadmin/internal/modules/identity/domain"
	"github.com/netyilei/netyadmin/internal/modules/message"
	"github.com/netyilei/netyadmin/internal/modules/message/application"
	"github.com/netyilei/netyadmin/internal/modules/rbac"
	rbacapi "github.com/netyilei/netyadmin/internal/modules/rbac/api"
	"github.com/netyilei/netyadmin/internal/modules/realtime"
	"github.com/netyilei/netyadmin/internal/modules/storage"
	"github.com/netyilei/netyadmin/internal/modules/users"
)

// assembly.go：模块装配清单单一入口。
// 拆卸步骤 = 删模块目录 + 删下方对应 Register 行（两步，项目照常编译运行）。
// 自带模块：audit（审计）+ ipac（IP 访问控制）+
// configcenter（动态配置）+ gw（网关治理+入口）；users 演示模块
// 随 US-01 按此模式登记。

// gatewayCapabilities 是 gw 模块运行所需的全部能力（含仅统计查询的 gw.stats）。
var gatewayCapabilities = []string{
	"gateway.control", "gateway.observe", "gateway.quota", "gateway.ws", "gw.stats",
}

func gatewayWanted(capPlan *capability.Plan) bool {
	return capPlan.ModuleEnabled("gw") && capPlan.AnyCapabilityEnabled(gatewayCapabilities...)
}

// moduleSet 是 registerModules 返回的已装配模块实例集合（各字段 nil=未启用）。
// 让 registerModules 保持单返回值并避免装配调用点展开十元组（审计 #49）。
type moduleSet struct {
	identity     *identity.Module
	rbac         *rbac.Module
	audit        *audit.Module
	configcenter *configcenter.Module
	content      *content.Module
	gw           *gw.Module
	realtime     *realtime.Module
	message      *message.Module
	users        *users.Module
	storage      *storage.Module
}

// registerModules 登记全部启用模块（Registry.Build 保证拓扑序与校验）。
// deps 为模块构造所需内核组件（bus reload 源/logger/keys/session Redis 地址/
// 协调面——realtime seq 计数与 App 维度限流消费/共享指标面——模块自注册指标）。
func registerModules(logger *slog.Logger, logMgr *klog.Manager, busInst *bus.Bus, registry *module.Registry,
	cfg *config.Config, signingKeys *keys.SigningKeys, redisAddr string, topology session.Topology,
	gwSecretKey []byte, piiKeys *primitives.PIIKeys, namespaceRoot string, coord *coordination.Coordination,
	metrics *observability.Metrics, capPlan *capability.Plan) (*moduleSet, error) {

	// identity JWT 签发器（keys.SigningKeys → application.Signer 适配）。
	signer := keysSigner{keys: signingKeys}

	reg := func(m module.Module, manifest []byte) error {
		mf, err := module.ParseManifest(manifest)
		if err != nil {
			return err
		}
		return registry.Register(m, mf)
	}
	auditMod := audit.New(logger.With("module", "audit"))
	if err := reg(auditMod, audit.ManifestYAML()); err != nil {
		return nil, err
	}
	configMod := configcenter.New(logger.With("module", "configcenter"), busInst)
	if err := reg(configMod, configcenter.ManifestYAML()); err != nil {
		return nil, err
	}
	var gwMod *gw.Module
	if capPlan.ModuleEnabled("gw") && capPlan.AnyCapabilityEnabled(gatewayCapabilities...) {
		var err error
		gwMod, err = gw.New(gwSecretKey, logMgr, busInst, capPlan.CapabilityEnabled)
		if err != nil {
			return nil, err
		}
		if err := reg(gwMod, gw.ManifestYAML()); err != nil {
			return nil, err
		}
	}
	rbacMod := rbac.New(logger.With("module", "rbac"), busInst)
	if err := reg(rbacMod, rbac.ManifestYAML()); err != nil {
		return nil, err
	}
	var realtimeMod *realtime.Module
	if capPlan.ModuleEnabled("realtime") && capPlan.AnyCapabilityEnabled("realtime.core", "gateway.ws") {
		realtimeMod = realtime.New(logger.With("module", "realtime"), coord, redisAddr, cfg.Redis.DB,
			namespaceRoot, topology, cfg.Realtime, capPlan.CapabilityEnabled) // 配置唯一源：kernel/config.Realtime
		if err := reg(realtimeMod, realtime.ManifestYAML()); err != nil {
			return nil, err
		}
	}
	var messageMod *message.Module
	if capPlan.ModuleEnabled("message") && cfg.Message.Enabled &&
		capPlan.AnyCapabilityEnabled("message.send", "message.inbox", "message.notice", "message.todo", "message.chat") { // ——false=零注册零开销（迁移恒登记，users 先例）
		messageMod = message.New(logMgr, application.Config{
			EmailDriver: cfg.Message.EmailDriver,
			SmsDriver:   cfg.Message.SmsDriver,
			SMTP: application.SMTPConfig{
				Host: cfg.Message.SMTP.Host, Port: cfg.Message.SMTP.Port,
				Username: cfg.Message.SMTP.Username, From: cfg.Message.SMTP.From,
				Password: cfg.Message.SMTPPassword.Value(),
			},
		}, metrics, capPlan.CapabilityEnabled)
		if err := reg(messageMod, message.ManifestYAML()); err != nil {
			return nil, err
		}
		// 仅 realtime 启用时注入 Publisher（禁用=零推送依赖，审计 #50）
		if realtimeMod != nil && cfg.Realtime.Enabled {
			messageMod.SetPublisher(realtimeMod.Publisher())
		}
	}
	var storageMod *storage.Module
	if capPlan.ModuleEnabled("storage") && cfg.Storage.Enabled && capPlan.AnyCapabilityEnabled("storage.upload", "storage.download", "storage.cdn") { //
		storageMod = storage.New(cfg.Storage.HMACSalt.Value(), cfg.Storage.CredentialsTTLSeconds, cfg.Storage.DownloadTTLSeconds, cfg.Storage.DownloadPrefixes, logMgr, busInst, capPlan.CapabilityEnabled)
		if err := reg(storageMod, storage.ManifestYAML()); err != nil {
			return nil, err
		}
	}
	var contentMod *content.Module
	if capPlan.ModuleEnabled("content") && cfg.Content.Enabled { // 模块开关（默认 false——legacy 升级零影响）
		contentMod = content.New()
		if err := reg(contentMod, content.ManifestYAML()); err != nil {
			return nil, err
		}
	}
	var usersMod *users.Module
	if capPlan.ModuleEnabled("users") && cfg.Users.Enabled { // 模块开关演示（US-01——false=零注册零开销）
		var err error
		usersMod, err = users.New(signingKeys.Signer(), signingKeys.Verifiers(), logMgr, cfg.Users.BcryptCost)
		if err != nil {
			return nil, err
		}
		if err := reg(usersMod, users.ManifestYAML()); err != nil {
			return nil, err
		}
		usersMod.SetPIIKeys(piiKeys) // phone 应用层加密/盲索引（email/username 明文）
	}
	identityMod := identity.New(logger.With("module", "identity"), redisAddr, cfg.Redis.DB, coord != nil, topology, sessionNamespace(cfg), signer, busInst, signingKeys, metrics)
	// 超管守卫数据源：rbac.AdminRoles → identity.RoleBindings（registry 晚绑定——
	// 构造早于 Registry.Build，请求期才 Resolve；端口缺席=未接线 fail-closed）。
	identityMod.SetRoleBindings(adminRoleDirectory{registry: registry})
	identityMod.SetCoordination(coord) // 账号维度登录失败锁定（counter 原语；nil 单机进程内）
	identityMod.SetPIIKeys(piiKeys)    // PII 加密/盲索引子钥（name/phone 落库加密）
	if err := reg(identityMod, identity.ManifestYAML()); err != nil {
		return nil, err
	}
	return &moduleSet{
		identity: identityMod, rbac: rbacMod, audit: auditMod, configcenter: configMod,
		content: contentMod, gw: gwMod, realtime: realtimeMod, message: messageMod,
		users: usersMod, storage: storageMod,
	}, nil
}

// keysSigner 把 keys.SigningKeys 适配为 identity/application.Signer。
type keysSigner struct{ keys *keys.SigningKeys }

func (s keysSigner) Sign(claims map[string]any) (string, error) {
	return primitives.SignJWT_RS256(s.keys.Signer(), claims)
}

// —— 审计中间件 ——
// adminapi 审计中间件装配。
// 访问流水面（HTTP/WS）2026-11-19全文件化不进 DB：HTTP=transport_access.log
// （mwAccessLog）、WS=realtime_access.log（wsAuditHooks 见 access.go）；本文件仅承载
// 审计合规面（操作/authz deny/限流/RPC 服务调用——G2 管理操作审计写 DB 红线）。
// ① operationAudit：管理端变更（POST/PUT/PATCH/DELETE 成功）落 Type=1 操作审计
//
//	——产生方=接入面（有 request_id/IP/UA； 登录审计同语义），
//	cmd 是组合根（assembly 同层），直调 audit Service 不违反模块互禁（§2）。
//
// ② onDenyAudit：authz deny 落 Type=3 SecurityRecord（security.md §2 越权必记）。
// Result 语义：操作审计只记成功（<400）——失败请求由 authz deny/限流/错误信封
// 各面覆盖，不双记；Detail 带方法/权限码/HTTP 状态，BizCode 不解析响应体（留空）。

// mutatingMethods 是产生操作审计的变更方法集合。
var mutatingMethods = map[string]bool{
	"POST": true, "PUT": true, "PATCH": true, "DELETE": true,
}

// baseRecord 填充接入面公共字段（产生方契约：IP/UA/request_id/trace_id
// 全链同源——各审计记录面共用，防口径漂移）。
func baseRecord(c *gin.Context) auditdomain.Record {
	return auditdomain.Record{
		IP:        c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		RequestID: c.GetString("request_id"),
		TraceID:   traceIDOf(c),
	}
}

// resultOfStatus HTTP 状态 → 审计 Result 唯一映射（>=500 error；>=400 deny；
// 其余 success）。
func resultOfStatus(status int) string {
	switch {
	case status >= 500:
		return auditdomain.ResultError
	case status >= 400:
		return auditdomain.ResultDeny
	default:
		return auditdomain.ResultSuccess
	}
}

// operationAuditMiddleware 管理端变更操作审计（组级挂载；成功变更记 operation；
// handler 级 403 业务拒绝记 deny——RBAC 中间件拒绝由 onDenyAudit 记
// authz.denied，ctxAuthzDeniedKey 标记避免双记；批量删除从请求体提取目标 ids
// 写入 detail——审计 #35）。
func operationAuditMiddleware(svc *auditapp.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		targetIDs := auditRequestTargetIDs(c)
		c.Next()
		if svc == nil || !mutatingMethods[c.Request.Method] {
			return
		}
		p := transport.PrincipalFrom(c)
		status := c.Writer.Status()
		if status >= 400 {
			// 仅记 handler 级 403（业务守卫拒绝：超管保护/自操作/状态冲突等）；
			// 401/400/5xx 由登录审计/校验/错误面覆盖。
			if status != http.StatusForbidden || p.ID == "" || c.GetBool(ctxAuthzDeniedKey) {
				return
			}
			rec := baseRecord(c)
			rec.Type = auditdomain.TypeOperation
			rec.ActorType = auditdomain.ActorAdmin
			rec.ActorID = p.ID
			rec.Action = operationAction(c)
			rec.Resource = c.FullPath()
			rec.Result = auditdomain.ResultDeny
			rec.BizCode = c.GetString("biz_code")
			rec.Detail = auditOperationDetail(c, targetIDs)
			svc.Write(c.Request.Context(), rec)
			return
		}
		if p.ID == "" {
			return // 公开端点（login/refresh）无主体——登录审计由 identity 事件面负责
		}
		rec := baseRecord(c)
		rec.Type = auditdomain.TypeOperation
		rec.ActorType = auditdomain.ActorAdmin
		rec.ActorID = p.ID
		rec.Action = operationAction(c)
		rec.Resource = c.FullPath()
		rec.Result = auditdomain.ResultSuccess
		rec.Detail = auditOperationDetail(c, targetIDs)
		svc.Write(c.Request.Context(), rec)
	}
}

// ctxAuthzDeniedKey 标记 RBAC 中间件已记 authz.denied（operation 审计不双记）。
const ctxAuthzDeniedKey = "authz_denied"

// auditRequestTargetIDs 提取变更请求体中的批量目标 ids（`{"ids":[...]}`；
// 读后回填 body 供 handler 正常绑定；上限 100 条防审计 detail 膨胀）。
func auditRequestTargetIDs(c *gin.Context) []string {
	if c.Request.Body == nil || c.Request.Method == http.MethodGet {
		return nil
	}
	// 仅小体积 JSON（读后回填）；multipart/流式大请求体不动（防截断）
	if !strings.Contains(c.GetHeader("Content-Type"), "application/json") ||
		c.Request.ContentLength <= 0 || c.Request.ContentLength > 64<<10 {
		return nil
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	var body struct {
		IDs []string `json:"ids"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.IDs) == 0 {
		return nil
	}
	if len(body.IDs) > 100 {
		return body.IDs[:100]
	}
	return body.IDs
}

func auditOperationDetail(c *gin.Context, targetIDs []string) map[string]any {
	detail := map[string]any{
		"method":    c.Request.Method,
		"status":    c.Writer.Status(),
		"perm":      c.GetString(transport.CtxPermKey),
		"target_id": c.Param("id"),
	}
	if len(targetIDs) > 0 {
		detail["target_ids"] = targetIDs
	}
	return detail
}

// operationAction 取操作名（路由声明的权限码优先——与 rbac_apis.act 同语义；
// 未声明路由回退 method+path）。
func operationAction(c *gin.Context) string {
	if perm := c.GetString(transport.CtxPermKey); perm != "" {
		return perm
	}
	return c.Request.Method + " " + c.FullPath()
}

// onDenyAudit 构造 authz deny 审计回调（10106 越权 SecurityRecord）。
func onDenyAudit(svc *auditapp.Service) func(*gin.Context, authn.Principal, string, string) {
	return func(c *gin.Context, p authn.Principal, perm, reason string) {
		if svc == nil {
			return
		}
		rec := baseRecord(c)
		rec.Type = auditdomain.TypeSecurity
		rec.ActorType = auditdomain.ActorAdmin
		rec.ActorID = p.ID
		rec.Action = "authz.denied"
		rec.Resource = c.FullPath()
		rec.Result = auditdomain.ResultDeny
		rec.BizCode = errorx.CodePermissionDenied // 10106——状态码单一源（禁止字面量）
		rec.Detail = map[string]any{"perm": perm, "reason": reason}
		c.Set(ctxAuthzDeniedKey, true) // operationAuditMiddleware 不双记
		svc.Write(c.Request.Context(), rec)
	}
}

// onAccessAudit RPC 访问审计回调（AccessRecord 产生方=transport RPC；
// caller/callee/port/method/result 全落 Type=2——svc 经 getter 晚绑定）。
// RPC 响应无信封业务码——BizCode 留空，HTTP 传输态入 Detail.status。
func onAccessAudit(getSvc func() *auditapp.Service) func(*gin.Context, string, string, string, string, int) {
	return func(c *gin.Context, caller, module, port, method string, status int) {
		svc := getSvc()
		if svc == nil {
			return
		}
		rec := baseRecord(c)
		rec.Type = auditdomain.TypeAccess
		rec.ActorType = auditdomain.ActorService
		rec.ActorID = caller
		rec.Action = module + "." + port + "." + method
		rec.Resource = "/internal/v1/rpc/" + module + "/" + port + "/" + method
		rec.Result = resultOfStatus(status)
		rec.Detail = map[string]any{"status": status}
		svc.Write(c.Request.Context(), rec)
	}
}

// bindAuthorizer 是 rbac.Authorizer 端口的绑定分派（/；§13.3
// local/remote 同接口——config.binding 段驱动；未声明端口=local）。
func bindAuthorizer(services *module.Services, entries []config.BindingEntry,
	factory func(baseURLs []string) (authz.Authorizer, error)) (authz.Authorizer, error) {

	target := binding.Target{Port: "rbac.Authorizer"}
	for _, e := range entries {
		if e.Port == target.Port {
			target.BaseURLs = e.BaseURLs
			break
		}
	}
	return binding.Bind(services, target, factory)
}

// rateLimitAuditCallback 限流触发审计回调（security.md §2 限流触发必记；
// 兑现——admin_login 为首个挂载消费方）。
// svc 经 getter 延迟解引用（构造早于 db-connect 赋值）；denied=false=不可用降级
// （fail-closed 拒绝面同记）。resource=策略名+维度键（非路由面——限流发生在路由前）。
func rateLimitAuditCallback(getSvc func() *auditapp.Service) func(*gin.Context, string, string, bool) {
	return func(c *gin.Context, policyName, dimKey string, denied bool) {
		svc := getSvc()
		if svc == nil {
			return
		}
		result := auditdomain.ResultDeny
		action := "ratelimit.denied"
		if !denied {
			action = "ratelimit.unavailable"
			result = auditdomain.ResultError
		}
		svc.Write(c.Request.Context(), auditdomain.Record{
			Type:      auditdomain.TypeSecurity,
			ActorType: auditdomain.ActorSystem,
			Action:    action,
			Resource:  policyName + ":" + dimKey,
			Result:    result,
			BizCode:   errorx.CodeTooManyRequests,
			IP:        c.ClientIP(),
			UserAgent: c.Request.UserAgent(),
			RequestID: c.GetString("request_id"),
			TraceID:   traceIDOf(c),
			Detail:    map[string]any{"policy": policyName, "dim_key": dimKey, "path": c.Request.URL.Path},
		})
	}
}

// traceIDOf 从请求 ctx 取 OTel trace（observability 注入面；空=未采样）。
func traceIDOf(c *gin.Context) string {
	return observability.TraceIDFrom(c.Request.Context())
}

// adminRoleDirectory 把 rbac.AdminRoles 端口适配为 identity 的管理员角色绑定面
// （超管守卫数据源；组合根跨模块接线——identity 不 import rbac，同
// messageDirectory 模式）。
type adminRoleDirectory struct{ registry *module.Registry }

var _ identityapplication.RoleBindings = adminRoleDirectory{}

func (d adminRoleDirectory) SuperAdminIDs(ctx context.Context) ([]string, error) {
	port, err := d.port()
	if err != nil {
		return nil, err
	}
	return port.SuperAdminIDs(ctx)
}

func (d adminRoleDirectory) UnbindAdmin(ctx context.Context, adminID string) error {
	port, err := d.port()
	if err != nil {
		return err
	}
	return port.UnbindAdmin(ctx, adminID)
}

// port 解析 rbac.AdminRoles；端口缺席归一为 identity 未接线哨兵（fail-closed）。
func (d adminRoleDirectory) port() (rbacapi.AdminRoles, error) {
	port, err := module.ResolveAs[rbacapi.AdminRoles](d.registry.Services, "rbac.AdminRoles")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", identitydomain.ErrAdminRolesNotWired, err)
	}
	return port, nil
}

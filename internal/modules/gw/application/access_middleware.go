// access_middleware.go：管理端/客户端面访问控制中间件（——admin/client
// 作为开放平台应用接入，接受应用级 IP 控制（组集判定）与访问频率限制）。
// 挂载惯例：adminapi/clientapi 路由组（authn 之前——IP 层最先判定）。
// 默认零强制：应用组集空=不做 IP 判定（零配置不拒）；rate_limit_enabled=false
// 时跳过频率判定——部署者在「IP 访问控制」绑组、在「应用平台」开限流后生效。
//
// 应用行数据源=gw 装载型快照（销项：原 30s 单机内存缓存与 edge
// 快照/DB 构成三源，停用生效延迟 30s 且多节点不一致；快照化后写路径 commit
// 即 Reload+广播，本面与 edge 同源同失效链）。
package application

import (
	"context"
	"crypto/subtle"
	"net/netip"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	"github.com/netyilei/netyadmin/internal/modules/gw/domain"
)

// EdgePassedHeader 是网关自环转发的内部标记头（P1-A：边缘已完成应用级判定——
// 内层 accessCtl 不得二次判定 IP 组集/重复扣应用 quota）。
// 防伪：值不是固定字面量，而是进程启动时生成的 32 字节随机令牌，仅注入网关
// 分派器与内层面级中间件；网关分派器转发前覆盖该头，外部请求无法猜测/伪造。
// 不依赖环回对端判断（--addr 绑定非环回地址时反代对端不是 loopback，且同机
// 反代存在外部可透传同名头的伪造型风险）。
const EdgePassedHeader = "X-NA-Edge-Passed"

// edgeForwardedBySelf 判定请求是否携带本进程网关分派器注入的内部令牌。
// token 为空（未装配）恒 false（fail-closed，不跳过访问控制）。
func edgeForwardedBySelf(c *gin.Context, token string) bool {
	if token == "" {
		return false
	}
	got := c.GetHeader(EdgePassedHeader)
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// AccessControlDeps 是面级访问控制中间件依赖。
type AccessControlDeps struct {
	// AppByKey 按 appKey 取应用行（未命中/禁用 → 拒——面未自举/停用即封闭）。
	// 生产=应用快照读（Service.AppByKey）；无缓存层——失效由写路径广播承担。
	AppByKey func(ctx context.Context, appKey string) (*domain.App, error)
	Engine   *IPEngine
	// EdgeToken 是本进程网关自环内部令牌（网关分派器与面级中间件共享；
	// 空=禁用跳过语义，所有内层请求都走访问控制）。
	EdgeToken string
	// Quota 应用级访问频率滑窗（app.RateLimitEnabled=true 时判定；allowed=false
	// reason 给出超限/不可用区分——中间件映射 429/503）。
	Quota func(ctx context.Context, app *domain.App, ip string) (allowed bool, reason string)
}

// AccessControlMiddleware 构造面级访问控制中间件（appKey=面绑定应用行）。
func AccessControlMiddleware(deps AccessControlDeps, appKey string) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 网关自环内层跳过（P1-A）：边缘管线已按调用方应用完成 IP/配额判定，
		// 内层面级判定只对直连流量成立（外层已校验内部令牌）。
		if edgeForwardedBySelf(c, deps.EdgeToken) {
			c.Next()
			return
		}
		app, err := deps.AppByKey(c.Request.Context(), appKey)
		if err != nil {
			transport.Fail(c, errorx.New(errorx.CodeUnavailable))
			c.Abort()
			return
		}
		if app.Status != domain.StatusEnabled {
			transport.Fail(c, errorx.New(errorx.CodeForbidden))
			c.Abort()
			return
		}
		ip, err := netip.ParseAddr(c.ClientIP())
		if err != nil {
			transport.Fail(c, errorx.New(errorx.CodeForbidden))
			c.Abort()
			return
		}
		// IP 组集判定（应用启用组集——严格合成 deny 优先；组集空=不限）
		d := deps.Engine.MatchGroups(ip, app.IPGroupIDs)
		if !d.Allowed {
			transport.Fail(c, errorx.New(errorx.CodeForbidden))
			c.Abort()
			return
		}
		// 应用级访问频率（quota 滑窗——rateLimitEnabled 才判定）
		if app.RateLimitEnabled && deps.Quota != nil {
			allowed, reason := deps.Quota(c.Request.Context(), app, c.ClientIP())
			if !allowed {
				code := errorx.CodeTooManyRequests
				if reason == "unavailable" {
					code = errorx.CodeUnavailable
				}
				transport.Fail(c, errorx.New(code))
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

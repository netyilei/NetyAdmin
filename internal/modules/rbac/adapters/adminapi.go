// adminapi.go：RBAC 管理 HTTP 端点——rbac 模块的 HTTP 适配（gin
// handlers 调 application.Service）。模块自注册模式：cmd 组装时经
// Module.RegisterAdminRoutes 挂到 adminapi 版本组，adminapi 门不 import 本模块。
// 链序：authRequired（authn，cmd/identity 面已判）→ AuthzMiddleware →
// RequirePerm → handler。写路径发布 platform.rbac.changed（application 编排）。
package adapters

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
	"github.com/netyilei/netyadmin/internal/modules/rbac/application"
	"github.com/netyilei/netyadmin/internal/modules/rbac/domain"
)

// Deps 是 handlers 依赖（module.go 装配注入）。
type Deps struct {
	Service    *application.Service
	Authorizer authz.Authorizer // RBAC 判定面（cmd 注入；nil=fail-closed 全拒）
	OnDeny     func(*gin.Context, authn.Principal, string, string)
}

// RegisterAdminRoutes 注册 RBAC 管理端点（module.go 调用；子文件按资源拆分）。
func RegisterAdminRoutes(rg gin.IRouter, deps Deps) {
	authzMW := transport.AuthzMiddleware(deps.Authorizer, transport.PrincipalFrom, deps.OnDeny)
	secured := func(perm string, h gin.HandlerFunc) []gin.HandlerFunc {
		return transport.Secured(authzMW, perm, h)
	}
	registerRoleRoutes(rg, deps, secured)
	registerMenuRoutes(rg, deps, secured)
	registerApiRoutes(rg, deps, secured)
	registerButtonRoutes(rg, deps, secured)
	// permissions=自查面（登录用户查自身权限码集——无 Perm 守卫； 前端按钮权限）
	rg.GET("/permissions", permissionsHandler(deps))
}

// secured 链类型（子文件共用签名）。
type securedChain func(perm string, h gin.HandlerFunc) []gin.HandlerFunc

// mapRbacError 领域哨兵 → 业务码（errorx 信封）：code 冲突 → 10004 conflict；
// 不存在 → 10003；超管保护/自操作（自我扩权）/绑定已存在/通配 → 10006 forbidden；
// code/path/状态非法 → 10002 validation；其余 → 10009（系统错误不外泄细节）。
func mapRbacError(err error) *errorx.Error {
	switch {
	case errors.Is(err, domain.ErrCodeTaken):
		return errorx.New(errorx.CodeConflict, "reason", "code taken")
	case errors.Is(err, domain.ErrStatusInvalid):
		return errorx.New(errorx.CodeValidationFailed, "fields", map[string]string{"status": "oneof"})
	case errors.Is(err, domain.ErrRoleCodeInvalid):
		return errorx.New(errorx.CodeValidationFailed, "fields", map[string]string{"code": "pattern"})
	case errors.Is(err, domain.ErrApiPathInvalid):
		return errorx.New(errorx.CodeValidationFailed, "fields", map[string]string{"path": "pattern"})
	case errors.Is(err, domain.ErrWildcardForbidden):
		return errorx.New(errorx.CodeForbidden)
	case errors.Is(err, domain.ErrGrantTargetNotFound):
		return errorx.New(errorx.CodeNotFound)
	case errors.Is(err, domain.ErrSuperAdminProtected), errors.Is(err, domain.ErrAlreadyBound),
		errors.Is(err, domain.ErrSelfModify):
		return errorx.New(errorx.CodeForbidden)
	case errors.Is(err, domain.ErrRoleNotFound), errors.Is(err, domain.ErrNotFound):
		return errorx.New(errorx.CodeNotFound)
	default:
		return errorx.New(errorx.CodeInternal)
	}
}

func writeRbacError(c *gin.Context, err error) {
	// FailOf 单一渲染面（HTTPStatusOf 与映射表同口径；补 X-Request-ID/request_id/
	// trace_id 与审计 biz_code 注入）。
	transport.FailOf(c, mapRbacError(err))
}

// optionalStatus 解析请求中的可选 status（nil=未提供；仅允许 1/2，显式 0 拒绝）。
// 未提供返回 0，由 application 层按创建/更新语义归一（默认启用/保留原值）。
func optionalStatus(c *gin.Context, p *int) (domain.Status, bool) {
	if p == nil {
		return 0, true
	}
	st := domain.Status(*p)
	if !st.Valid() {
		transport.Fail(c, errorx.New(errorx.CodeValidationFailed, "fields", map[string]string{"status": "oneof"}))
		return 0, false
	}
	return st, true
}

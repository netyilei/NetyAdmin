// diagnostics_routes.go：诊断数据面（七类快照）管理端点——JWT + RBAC
// admin.system.diagnostics（原实现只挂 authn，任意管理员可读全量诊断）。
package main

import (
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/errorx"
	"github.com/netyilei/netyadmin/internal/kernel/observability"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/transport"
)

// diagPermRead 诊断面权限码（与 rbac_apis 种子对偶——check-rbac-perms）。
const diagPermRead = "admin.system.diagnostics"

// diagPermResource 是诊断权限三元组的路由模板（与 rbac_apis 种子一致；pprof
// 运维面复用同一权限三元组时以其作 Authorize 的 resource）。
const diagPermResource = "/admin/v1/system/diagnostics"

// RegisterDiagnosticsRoutes 注册诊断面端点（authed 组；权限 admin.system.diagnostics）。
func RegisterDiagnosticsRoutes(authed gin.IRouter, diag *observability.Registry, authorizer authz.Authorizer,
	onDeny func(*gin.Context, authn.Principal, string, string)) {

	authzMW := transport.AuthzMiddleware(authorizer, transport.PrincipalFrom, onDeny)
	secured := func(perm string, h gin.HandlerFunc) []gin.HandlerFunc {
		return transport.Secured(authzMW, perm, h)
	}
	grp := authed.Group("/system")
	grp.GET("/diagnostics", secured(diagPermRead, listDiagnosticsHandler(diag))...)
	grp.GET("/diagnostics/:name", secured(diagPermRead, diagnosticDetailHandler(diag))...)
}

// listDiagnosticsHandler 已登记诊断面名称清单。
// @Summary 诊断分类清单
// @Description 已登记诊断面名称列表（modules/bindings/hooks/bus/events/scheduler 等）。
// @Tags system
// @ID admin.system.diagnostics.list
// @Produce json
// @Success 200 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Router /admin/v1/system/diagnostics [get]
func listDiagnosticsHandler(diag *observability.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		transport.OK(c, diag.Names())
	}
}

// diagnosticDetailHandler 单个诊断面快照。
// @Summary 诊断面快照
// @Description 按名称返回单个诊断面快照（未登记 → 10003）。
// @Tags system
// @ID admin.system.diagnostics.detail
// @Produce json
// @Param name path string true "诊断面名称"
// @Success 200 {object} errorx.Envelope
// @Failure 401 {object} errorx.Envelope
// @Failure 403 {object} errorx.Envelope
// @Failure 404 {object} errorx.Envelope
// @Router /admin/v1/system/diagnostics/{name} [get]
func diagnosticDetailHandler(diag *observability.Registry) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		snap := diag.Snapshot(c.Request.Context())
		v, ok := snap[name]
		if !ok {
			transport.Fail(c, errorx.New(errorx.CodeNotFound, "reason", fmt.Sprintf("diagnostic %q not registered", name)))
			return
		}
		transport.OK(c, v)
	}
}

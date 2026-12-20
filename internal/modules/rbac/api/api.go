// Package api 是 rbac 模块的跨模块端口（授权判定面 + 管理员角色绑定维护面）。
// 接口定义在 kernel 单一源（security/authz），本包只做模块级消费入口别名——
// 下游 import 本包即可注入 Authorizer 依赖。
package api

import (
	"context"

	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
)

// Authorizer 是授权判定端口（注册名 `rbac.Authorizer`）：
//
//	authzr, err := module.ResolveAs[rbacapi.Authorizer](registry.Services, "rbac.Authorizer")
//	err = authzr.Authorize(ctx, principal, "order:create")
//
// 策略经管理端维护并热更广播；下游只做判定。
type Authorizer = authz.Authorizer

// AdminRoles 是管理员↔角色绑定的跨模块维护端口（注册名 `rbac.AdminRoles`）：
//
//	roles, err := module.ResolveAs[rbacapi.AdminRoles](registry.Services, "rbac.AdminRoles")
//	supers, err := roles.SuperAdminIDs(ctx)
//
// 消费方=组合根适配（identity 超管守卫——模块间不互 import internal）。
type AdminRoles interface {
	// SuperAdminIDs 返回绑定 super-admin 角色的管理员 ID 列表（超管名单）。
	SuperAdminIDs(ctx context.Context) ([]string, error)
	// UnbindAdmin 解绑管理员的全部角色绑定——仅用于管理员已被删除后的清理
	// （主体不存在，不受自操作/超管摘除保护；对在职管理员调用会摘掉其权限）。
	UnbindAdmin(ctx context.Context, adminID string) error
}

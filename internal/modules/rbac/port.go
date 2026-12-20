// port.go：api.AdminRoles 的模块侧实现（application.Service 委托）。
package rbac

import (
	"context"

	"github.com/netyilei/netyadmin/internal/modules/rbac/api"
	"github.com/netyilei/netyadmin/internal/modules/rbac/application"
)

// adminRolesPort 实现 api.AdminRoles（注册名 rbac.AdminRoles）。
type adminRolesPort struct{ svc *application.Service }

var _ api.AdminRoles = adminRolesPort{}

// SuperAdminIDs 适配 Service.SuperAdminIDs。
func (p adminRolesPort) SuperAdminIDs(ctx context.Context) ([]string, error) {
	return p.svc.SuperAdminIDs(ctx)
}

// UnbindAdmin 适配 Service.UnbindAdmin。
func (p adminRolesPort) UnbindAdmin(ctx context.Context, adminID string) error {
	return p.svc.UnbindAdmin(ctx, adminID)
}

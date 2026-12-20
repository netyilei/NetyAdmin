// Package content 是内容/文章模块的装配入口。
// 职责边界：只做依赖装配与注册（Init 注册迁移/解析跨模块端口），业务在 application，持久化在 adapters。
package content

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/kernel/state/cache"
	"github.com/netyilei/netyadmin/internal/modules/content/adapters"
	"github.com/netyilei/netyadmin/internal/modules/content/application"
	identityapi "github.com/netyilei/netyadmin/internal/modules/identity/api"
	storageapi "github.com/netyilei/netyadmin/internal/modules/storage/api"
)

//go:embed all:migrations
var migrationsFS embed.FS

//go:embed module.yaml
var manifestYAML []byte

// ManifestYAML 返回内嵌 module.yaml（单二进制部署不依赖源码目录）。
func ManifestYAML() []byte { return manifestYAML }

// Migrations 返回模块迁移源。
func Migrations() fs.FS { return database.MigrationsOf(migrationsFS) }

// Module 实现 kernel/module 契约。
type Module struct {
	service *application.Service
}

// New 构造模块实例（纯构造禁 IO；repo/端口经 Init/AttachDB 注入）。
func New() *Module { return &Module{service: application.New()} }

// Name 实现 Module。
func (m *Module) Name() string { return "content" }

// DependsOn 实现 Module（与 manifest.depends_on 保持一致）。
func (m *Module) DependsOn() []string { return []string{"identity", "storage"} }

// Init 纯装配：迁移源登记 + 解析 identity/storage 端口（拓扑序保证依赖先 Init）。
func (m *Module) Init(_ context.Context, r *module.Registry) error {
	if err := r.Migrations.Register(m.Name(), Migrations()); err != nil {
		return fmt.Errorf("content: register migrations: %w", err)
	}
	idPort, err := module.ResolveAs[identityapi.Identity](r.Services, "identity.Service")
	if err != nil {
		return fmt.Errorf("content: resolve identity.Service: %w", err)
	}
	upPort, err := module.ResolveAs[storageapi.UploadService](r.Services, "storage.UploadService")
	if err != nil {
		return fmt.Errorf("content: resolve storage.UploadService (storage.upload capability required): %w", err)
	}
	m.service.AttachPorts(idPort, upPort)
	cacheStore, err := module.ResolveAs[*cache.Store](r.Services, "kernel.Cache")
	if err != nil {
		return fmt.Errorf("content: resolve kernel.Cache: %w", err)
	}
	if err := m.service.AttachCache(cacheStore); err != nil {
		return fmt.Errorf("content: attach cache: %w", err)
	}
	return nil
}

// AttachDB 在 DB 连接后由装配调用（repo 注入）。
func (m *Module) AttachDB(pool *database.Pool, _ context.Context) error {
	if pool == nil {
		return errors.New("content: nil pool")
	}
	m.service.AttachRepos(adapters.NewCategoryRepo(pool), adapters.NewArticleRepo(pool))
	return nil
}

// Service 访问器。
func (m *Module) Service() *application.Service { return m.service }

// RegisterAdminRoutes 注册内容管理端点（cmd 组合根调用）。
func (m *Module) RegisterAdminRoutes(authed gin.IRouter,
	authorizer authz.Authorizer, onDeny func(*gin.Context, authn.Principal, string, string)) error {
	adapters.RegisterAdminRoutes(authed, adapters.AdminDeps{
		Service: m.service, Authorizer: authorizer, OnDeny: onDeny,
	})
	return nil
}

// RegisterClientRoutes 注册公开只读端点（不依赖 users 鉴权面）。
func (m *Module) RegisterClientRoutes(registrar gin.IRouter, rl gin.HandlerFunc) {
	adapters.RegisterClientRoutes(registrar, m.service, rl)
}

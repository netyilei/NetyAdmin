// Package storage 是对象存储模块——存储配置/S3 通用协议驱动
// （minio-go，兼容 AWS S3/MinIO/其他 S3 端点）/presigned 直传凭证/HMAC
// complete 防伪/过期清理 Job。驱动模式（精神「通用协议优先」）：
// S3 API 即通用协议；厂商专用驱动下游按 domain.StorageDriver 自写。
// 模块契约边界：module.go 只做装配注册，业务在 application，存储在 adapters。
package storage

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/netyilei/netyadmin/internal/kernel/bus"
	"github.com/netyilei/netyadmin/internal/kernel/database"
	klog "github.com/netyilei/netyadmin/internal/kernel/log"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/refresh"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/modules/storage/adapters"
	"github.com/netyilei/netyadmin/internal/modules/storage/api/events"
	"github.com/netyilei/netyadmin/internal/modules/storage/application"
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
	capOn   func(string) bool
	bus     *bus.Bus // 配置变更广播（DomainBroadcast——跨节点驱动缓存失效）
	logger  *slog.Logger
}

func (m *Module) capEnabled(id string) bool {
	return m.capOn == nil || m.capOn(id)
}

func (m *Module) uploadEnabled() bool {
	return m.capEnabled("storage.upload") || m.capEnabled("storage.cdn")
}

func (m *Module) downloadEnabled() bool { return m.capEnabled("storage.download") }

// New 构造（hmacSalt=complete 防伪盐 env Secret——空=complete 全拒 fail-closed；
// ttlSeconds=凭证有效期配置面——credentials_ttl_seconds，0=默认 900；
// downloadTTLSeconds=下载 URL 默认/上限——download_ttl_seconds，0=默认 300；
// downloadPrefixes=下载 key 前缀白名单，空=不限）。
func New(hmacSalt string, ttlSeconds, downloadTTLSeconds int, downloadPrefixes []string, logMgr *klog.Manager, b *bus.Bus, caps ...func(string) bool) *Module {
	access := logMgr.Logger("storage", "access")
	capOn := func(string) bool { return true }
	if len(caps) > 0 && caps[0] != nil {
		capOn = caps[0]
	}
	return &Module{capOn: capOn, bus: b, logger: logMgr.Logger("storage", "app"), service: application.New(application.Config{
		HMACSalt:         hmacSalt,
		CredentialsTTL:   time.Duration(ttlSeconds) * time.Second,
		DownloadTTL:      time.Duration(downloadTTLSeconds) * time.Second,
		DownloadPrefixes: downloadPrefixes,
	}, hmacSalt, access)}
}

// Name 实现 Module。
func (m *Module) Name() string { return "storage" }

// DependsOn 实现 Module（无业务模块依赖）。
func (m *Module) DependsOn() []string { return nil }

// Init 纯装配：迁移源/Job 注册/Port Expose（禁 IO——repo 由 Attach 注入）。
func (m *Module) Init(_ context.Context, r *module.Registry) error {
	if err := r.Migrations.Register(m.Name(), Migrations()); err != nil {
		return fmt.Errorf("storage: register migrations: %w", err)
	}
	// 配置变更事件目录（自发布自订阅——跨节点驱动缓存失效收敛）。
	r.Events.Register(m.Name(), module.EventPublish, []string{events.TopicConfigChanged})
	r.Events.Register(m.Name(), module.EventSubscribe, []string{events.TopicConfigChanged})
	if m.capEnabled("storage.upload") {
		if err := r.Jobs.Register(m.Name(), application.NewCleanupJob(m.service).Name(),
			application.NewCleanupJob(m.service)); err != nil {
			return fmt.Errorf("storage: register cleanup job: %w", err)
		}
	}
	if m.uploadEnabled() {
		if err := r.Services.Expose("storage.UploadService", uploadPort{m.service}); err != nil {
			return fmt.Errorf("storage: expose service: %w", err)
		}
	}
	if m.downloadEnabled() {
		if err := r.Services.Expose("storage.DownloadService", downloadPort{m.service}); err != nil {
			return fmt.Errorf("storage: expose download service: %w", err)
		}
	}
	return nil
}

// AttachDB 在 DB 连接后由装配调用（配置变更广播接线：本节点写路径发布
// DomainBroadcast，各节点订阅后清驱动缓存；广播丢失时驱动缓存 TTL 兜底）。
func (m *Module) AttachDB(pool *database.Pool, _ context.Context) error {
	if pool == nil {
		return errors.New("storage: nil pool") // 批间一致性——audit/message 同守卫
	}
	m.service.Attach(&application.RepoPair{
		Configs: adapters.NewStorageConfigRepo(pool),
		Records: adapters.NewUploadRecordRepo(pool),
	})
	m.service.SetConfigChanged(func(ctx context.Context) {
		if m.bus == nil {
			return
		}
		if err := m.bus.Publish(ctx, bus.Message{Topic: events.TopicConfigChanged},
			bus.WithDomain(bus.DomainBroadcast)); err != nil {
			m.logger.Warn("storage: config changed publish failed (driver cache TTL fallback)", "err", err)
		}
	})
	if m.bus != nil {
		if err := refresh.Subscribe(m.bus, events.TopicConfigChanged, "storage: driver cache invalidate",
			func(context.Context) error { m.service.InvalidateDriverCache(); return nil }, m.logger); err != nil {
			return err
		}
	}
	return nil
}

// Service 访问器。
func (m *Module) Service() *application.Service { return m.service }

// RegisterAdminRoutes 注册存储管理端点（cmd 组合根调用）。
func (m *Module) RegisterAdminRoutes(authed gin.IRouter,
	authorizer authz.Authorizer, onDeny func(*gin.Context, authn.Principal, string, string)) error {

	adapters.RegisterAdminRoutes(authed, adapters.AdminDeps{
		Service: m.service, Authorizer: authorizer, OnDeny: onDeny,
		CapabilityEnabled: m.capEnabled,
	})
	return nil
}

// RegisterClientRoutes 注册 client 上传/下载端点（authed 组由 users JWT
// 中间件承载——cmd 接线；principal 即 uploader）。
func (m *Module) RegisterClientRoutes(authed gin.IRouter) {
	adapters.RegisterClientRoutes(authed, m.service, m.capEnabled)
}

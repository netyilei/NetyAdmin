// Package message 是消息通知模块——模板/发送记录/驱动模式
// （精神：email=SMTP 标准协议内置驱动；sms=log 默认驱动+驱动注册
// 表开放——厂商驱动下游按 domain.Driver 契约自写 Register 注册）。
// 发送路径：模板渲染 → 异步 worker → active 驱动 → 记录台账；retry Job 周期
// 扫 pending/failed（≤MaxRetries）。
package message

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/gin-gonic/gin"
	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/log"
	"github.com/netyilei/netyadmin/internal/kernel/module"
	"github.com/netyilei/netyadmin/internal/kernel/observability"
	"github.com/netyilei/netyadmin/internal/kernel/security/authn"
	"github.com/netyilei/netyadmin/internal/kernel/security/authz"
	"github.com/netyilei/netyadmin/internal/modules/message/adapters"
	messageapi "github.com/netyilei/netyadmin/internal/modules/message/api"
	"github.com/netyilei/netyadmin/internal/modules/message/application"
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
	notice  *application.NoticeService
	todo    *application.TodoService
	chat    *application.ChatService
	capOn   func(string) bool
}

func (m *Module) capEnabled(id string) bool {
	return m.capOn == nil || m.capOn(id)
}

// SendEnabled 报告 message.send 能力（模板/发送/重试 worker/SMTP 配置路由）。
func (m *Module) SendEnabled() bool { return m.capEnabled("message.send") }

// New 构造（logMgr=消息模块日志面——access 流水+log 驱动出口；cfg=驱动选择
// 与 SMTP 参数——kernel config.Message 映射；obs=共享指标面，nil=不出指标）。
func New(logMgr *log.Manager, cfg application.Config, obs *observability.Metrics, caps ...func(string) bool) *Module {
	capOn := func(string) bool { return true }
	if len(caps) > 0 && caps[0] != nil {
		capOn = caps[0]
	}
	var opts []application.Option
	if !capOn("message.send") {
		opts = append(opts, application.WithoutWorker())
	}
	errorLog := logMgr.Logger("message", "error")
	return &Module{
		capOn:   capOn,
		service: application.New(cfg, logMgr.Logger("message", "access"), errorLog, obs, opts...),
		notice:  application.NewNoticeService(errorLog),
		todo:    application.NewTodoService(errorLog),
		chat:    application.NewChatService(errorLog),
	}
}

// SetPublisher 注入 realtime.Publisher（可选；realtime 关闭时 nil=仅落库）。
func (m *Module) SetPublisher(p application.Publisher) {
	m.notice.SetPublisher(p)
	m.todo.SetPublisher(p)
	m.chat.SetPublisher(p)
}

// SetDirectory 注入管理员/用户只读资料目录（聊天成员校验/展示）。
func (m *Module) SetDirectory(d messageapi.PrincipalDirectory) { m.chat.SetDirectory(d) }

// Name 实现 Module。
func (m *Module) Name() string { return "message" }

// DependsOn 实现 Module（无业务模块依赖）。
func (m *Module) DependsOn() []string { return nil }

// Init 纯装配：迁移源/Port Expose（禁 IO——worker 由 Attach 启动）。
func (m *Module) Init(_ context.Context, r *module.Registry) error {
	if err := r.Migrations.Register(m.Name(), Migrations()); err != nil {
		return fmt.Errorf("message: register migrations: %w", err)
	}
	if m.capEnabled("message.send") {
		if err := r.Services.Expose("message.Sender", senderPort{m.service}); err != nil {
			return fmt.Errorf("message: expose sender: %w", err)
		}
		if err := r.Services.Expose("message.Templates", templatesPort{m.service}); err != nil {
			return fmt.Errorf("message: expose templates: %w", err)
		}
		if err := r.Jobs.Register(m.Name(), application.NewRetryJob(m.service).Name(),
			application.NewRetryJob(m.service)); err != nil {
			return fmt.Errorf("message: register retry job: %w", err)
		}
	}
	if m.capEnabled("message.notice") {
		if err := r.Services.Expose("message.Notice", noticePort{m.notice}); err != nil {
			return fmt.Errorf("message: expose notice: %w", err)
		}
	}
	if m.capEnabled("message.todo") {
		if err := r.Services.Expose("message.Todo", todoPort{m.todo}); err != nil {
			return fmt.Errorf("message: expose todo: %w", err)
		}
	}
	if m.capEnabled("message.chat") {
		if err := r.Services.Expose("message.Chat", chatPort{m.chat}); err != nil {
			return fmt.Errorf("message: expose chat: %w", err)
		}
	}
	return nil
}

// AttachDB 在 DB 连接后由装配调用（repo 注入+发送 worker 启动——audit 同惯例）。
func (m *Module) AttachDB(pool *database.Pool, startCtx context.Context) error {
	if pool == nil {
		return errors.New("message: nil pool")
	}
	if err := m.service.Attach(startCtx, &application.RepoPair{
		Templates: adapters.NewTemplateRepo(pool),
		Records:   adapters.NewRecordRepo(pool),
		Inbox:     adapters.NewRecordRepo(pool),
	}); err != nil {
		return err
	}
	m.notice.AttachRepo(adapters.NewNoticeRepo(pool))
	m.todo.AttachRepo(adapters.NewTodoRepo(pool))
	m.chat.AttachRepo(adapters.NewChatRepo(pool))
	return nil
}

// Service 访问器（adminapi 端点+retry Job 消费）。
func (m *Module) Service() *application.Service { return m.service }

// RegisterClientInboxRoutes 注册站内信 client 端点（authed 组由
// users JWT 中间件承载——cmd 接线；user_id 取 principal 防越权）。
func (m *Module) RegisterClientInboxRoutes(authed gin.IRouter) {
	if !m.capEnabled("message.inbox") {
		return
	}
	adapters.RegisterInboxClientRoutes(authed, m.service)
}

// RegisterCenterClientRoutes 注册 C 端聊天端点（message.chat 能力门禁）。
func (m *Module) RegisterCenterClientRoutes(authed gin.IRouter) {
	if !m.capEnabled("message.chat") {
		return
	}
	adapters.RegisterCenterClientRoutes(authed, adapters.ClientCenterDeps{Chat: m.chat})
}

// RegisterAdminRoutes 注册消息管理端点（cmd 组合根调用）。
func (m *Module) RegisterAdminRoutes(authed gin.IRouter,
	authorizer authz.Authorizer, onDeny func(*gin.Context, authn.Principal, string, string)) error {

	deps := adapters.Deps{
		Service:           m.service,
		Notice:            m.notice,
		Todo:              m.todo,
		Chat:              m.chat,
		Authorizer:        authorizer,
		OnDeny:            onDeny,
		CapabilityEnabled: m.capEnabled,
	}
	adapters.RegisterAdminRoutes(authed, deps)
	adapters.RegisterCenterAdminRoutes(authed, deps)
	return nil
}

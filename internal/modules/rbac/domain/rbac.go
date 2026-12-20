// rbac.go：RBAC 领域模型与存储契约（RB-01 + 管理面）。
// 判定链：Casbin p 策略=role_apis×apis（"role:<code>" → path/act），g 绑定=
// admin_roles（admin ID → "role:<code>"）——**角色不进 token**：变更后 reload 即生效，
// 无需重登录（优于 token 携带角色的即时性）。判定主体=Principal.ID（admin ID）。
// 判定 act=权限码（路由经 transport.RequirePerm 声明，rbac_apis.act 登记同值；
// method 列是路由登记元数据，不进 Casbin 判定）。
// 展示面：menus/buttons 不进判定（前端树/按钮显隐）；apis 是唯一判定数据源。
package domain

import (
	"context"
	"errors"
	"regexp"
	"time"
)

// RoleStatus 是角色/API 状态（rbac_roles/rbac_apis.status smallint 镜像）。
type Status int8

const (
	StatusEnabled  Status = 1
	StatusDisabled Status = 2
)

// Valid 校验状态枚举（写路径必须显式合法；0 仅作为「未提供」占位由服务层归一）。
func (s Status) Valid() bool { return s == StatusEnabled || s == StatusDisabled }

// 超管角色/通配 API 的种子固定 ID（12550/12552 seed 同值——bootstrap 绑定查找键）。
const (
	SuperAdminRoleID   = "rbac-role-super-admin"
	SuperAdminRoleCode = "super-admin"
	WildcardApiID      = "rbac-api-wildcard"
)

// PolicyRolePrefix 是 Casbin 策略角色侧的名字空间前缀：p.sub 与 g 第二项一律
// "role:<code>"。g 是传递继承——角色码与管理员 ID 共用名字空间时，把角色码改成
// 某超管的管理员 ID 即可连链 g(自己, 超管ID) → g(超管ID, super-admin) 提权；
// 前缀使角色名（ULID 管理员 ID 不含冒号）与主体名不可能重合。
const PolicyRolePrefix = "role:"

// PolicyRoleName 角色码 → 策略名（p.sub / g 第二项的唯一出口）。
func PolicyRoleName(code string) string { return PolicyRolePrefix + code }

// PolicyRow 是一条 Casbin 策略行（loader 输出；persist.LoadPolicyArray 契约——
// 行首 ptype：["p", PolicyRoleName(code), path, act] / ["g", adminID, PolicyRoleName(code)]）。
type PolicyRow = []string

// roleCodeRE 是角色码白名单（字母/数字/._-，2–64）：不含冒号（策略名字空间
// 分隔符）、空白与正则/通配元字符；种子 super-admin 与 RPC 调用方角色码同形。
var roleCodeRE = regexp.MustCompile(`^[A-Za-z0-9._-]{2,64}$`)

// ValidRoleCode 判定角色码是否合法（创建与更新同口径）。
func ValidRoleCode(code string) bool { return roleCodeRE.MatchString(code) }

// apiPathRE 是 API 判定行 path 白名单（/ 开头；字母/数字/_/:/-，: 仅作 keyMatch2
// 参数占位）。匹配器 keyMatch2 把 path 当正则编译（仅 :param 与 /* 被替换）——
// 白名单外的字符（. * + ? ( ) [ ] { } | ^ $ \ 空白…）一律拒绝，杜绝登记 /.+
// 之类的全量匹配行。通配 * 仅系统种子行持有。
var apiPathRE = regexp.MustCompile(`^/[A-Za-z0-9_/:-]*$`)

// ValidApiPath 判定 API 判定行 path 是否合法（登记创建与更新同口径）。
func ValidApiPath(path string) bool { return apiPathRE.MatchString(path) }

// Role 是角色实体（管理面全字段；json 面向 HTTP 响应——api-style §2 camelCase）。
type Role struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	Status    Status    `json:"status"`
	Remark    string    `json:"remark"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Menu 是管理端菜单实体（前端树展示面；判定不消费）。
type Menu struct {
	ID        string `json:"id"`
	ParentID  string `json:"parentId"` // 空=根
	Name      string `json:"name"`
	Path      string `json:"path"`
	Component string `json:"component"` // 前端视图路径（Geeker 动态路由消费）
	Icon      string `json:"icon"`      // Element Plus 图标名
	// Module 是菜单所属模块（空=常显；非空时模块未启用则路由树不可见——
	// 与模块开关 message/storage/users.enabled 对齐，避免死菜单）。
	Module    string    `json:"module"`
	SortOrder int       `json:"sortOrder"`
	Hidden    bool      `json:"hidden"`
	Status    Status    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// MenuNode 是树化菜单节点（RouteTree 输出—— 前端动态路由消费）。
type MenuNode struct {
	Menu
	Children []MenuNode `json:"children,omitempty"`
}

// Api 是 API 判定登记实体（Casbin obj=path act=权限码；method=登记元数据）。
type Api struct {
	ID        string    `json:"id"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Act       string    `json:"act"`
	Summary   string    `json:"summary"`
	Status    Status    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Button 是按钮权限码实体（前端动作显隐；判定面仍走对应 API 行）。
type Button struct {
	ID        string    `json:"id"`
	MenuID    string    `json:"menuId"`
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

// RoleListFilter 是角色列表过滤（零值=不过滤）。
type RoleListFilter struct {
	Code   string
	Name   string
	Status Status
	Offset int
	Limit  int
}

// 领域错误。
var (
	// ErrRoleNotFound：角色不存在（绑定/查询面）。
	ErrRoleNotFound = errors.New("rbac: role not found")
	// ErrNotFound：通用无结果。
	ErrNotFound = errors.New("rbac: not found")
	// ErrAlreadyBound：绑定已存在（幂等写前的业务判定面）。
	ErrAlreadyBound = errors.New("rbac: already bound")
	// ErrCodeTaken：角色 code 唯一冲突（管理面创建）。
	ErrCodeTaken = errors.New("rbac: role code taken")
	// ErrSuperAdminProtected：超管角色写保护（通配语义载体——改/禁/删即全权面漂移）。
	ErrSuperAdminProtected = errors.New("rbac: super-admin role protected")

	// ErrStatusInvalid：状态值非法（仅允许 enabled/disabled；防 status=0 静默失活）。
	ErrStatusInvalid = errors.New("rbac: invalid status")
	// ErrWildcardForbidden：通配 API 为 super-admin 系统专用能力，禁止经管理面
	// 创建/改/禁/删或绑定给普通角色（防提权与超管锁死）。
	ErrWildcardForbidden = errors.New("rbac: wildcard api is system-protected")
	// ErrGrantTargetNotFound：授权绑定目标（菜单/API/按钮）不存在。
	ErrGrantTargetNotFound = errors.New("rbac: grant target not found")

	// ErrSelfModify：操作者修改自身绑定（安-A3 防自锁——用其他
	// 管理员操作；bootstrap super-admin 摘除同受 ErrSuperAdminProtected 保护）；
	// 操作者给自身绑定的角色改授权（自我扩权）同受此哨兵保护。
	ErrSelfModify = errors.New("rbac: self modify forbidden")
	// ErrRoleCodeInvalid：角色码不在白名单内（管理面创建/更新）。
	ErrRoleCodeInvalid = errors.New("rbac: role code invalid")
	// ErrApiPathInvalid：API 判定行 path 含白名单外字符（管理面登记/更新）。
	ErrApiPathInvalid = errors.New("rbac: api path invalid")
)

// Repo 是 RBAC 存储契约（application 定义、adapters 实现——依赖向内）。
// 判定面（loader/绑定）与管理面（CRUD/授权绑定）共同构成 Service 全部存储需求。
type Repo interface {
	// —— 判定面（RB-01 loader/绑定）——

	// LoadPolicyRows 输出全部启用 Casbin 策略行（p = role_apis×apis×roles；
	// g = admin_roles×roles）。禁用角色/API 不输出。角色侧一律 PolicyRoleName。
	LoadPolicyRows(ctx context.Context) ([]PolicyRow, error)
	// SuperAdminIDs 输出绑定 super-admin 角色的管理员 ID（超管名单只读面）。
	SuperAdminIDs(ctx context.Context) ([]string, error)
	// FindRoleIDByCode 按角色码取 ID（bootstrap 绑定查找）。
	FindRoleIDByCode(ctx context.Context, code string) (string, error)
	// BindAdmin 绑定 admin↔角色（幂等 ON CONFLICT）。
	BindAdmin(ctx context.Context, adminID, roleID string) error
	// HasAdminBinding 判定绑定是否存在。
	HasAdminBinding(ctx context.Context, adminID, roleID string) (bool, error)

	// —— 角色管理——

	ListRoles(ctx context.Context, f RoleListFilter) ([]Role, int64, error)
	GetRole(ctx context.Context, id string) (Role, error)
	InsertRole(ctx context.Context, r Role) error
	UpdateRole(ctx context.Context, r Role) error
	// DeleteRole 删除角色并级联清理授权行（role_menus/role_apis/role_buttons/
	// admin_roles——单事务内，残留授权行会成为 loader 幽灵数据）。
	DeleteRole(ctx context.Context, id string) error

	// —— 菜单管理 ——

	ListMenus(ctx context.Context) ([]Menu, error)
	GetMenu(ctx context.Context, id string) (Menu, error)
	InsertMenu(ctx context.Context, m Menu) error
	UpdateMenu(ctx context.Context, m Menu) error
	// DeleteMenus 删除菜单并级联清理 role_menus（残留授权行=前端树幽灵数据）。
	DeleteMenus(ctx context.Context, ids []string) error

	// —— API 登记 ——

	ListApis(ctx context.Context) ([]Api, error)
	GetApi(ctx context.Context, id string) (Api, error)
	InsertApi(ctx context.Context, a Api) error
	UpdateApi(ctx context.Context, a Api) error
	DeleteApi(ctx context.Context, id string) error

	// —— 按钮管理 ——

	ListButtons(ctx context.Context, menuID string) ([]Button, error)
	InsertButton(ctx context.Context, b Button) error
	UpdateButton(ctx context.Context, b Button) error
	DeleteButton(ctx context.Context, id string) error

	// —— 授权绑定（全量替换语义——管理端树勾选保存）——

	// RoleMenuIDs/RoleApiIDs/RoleButtonIDs 读当前授权集（前端回显）。
	RoleMenuIDs(ctx context.Context, roleID string) ([]string, error)
	RoleApiIDs(ctx context.Context, roleID string) ([]string, error)
	RoleButtonIDs(ctx context.Context, roleID string) ([]string, error)
	// SetRoleMenus/SetRoleApis/SetRoleButtons 全量替换（单事务 delete+insert；
	// 空集=清空）。SetRoleApis 影响 Casbin p 策略——调用方发布 reload 事件。
	SetRoleMenus(ctx context.Context, roleID string, menuIDs []string) error
	SetRoleApis(ctx context.Context, roleID string, apiIDs []string) error
	SetRoleButtons(ctx context.Context, roleID string, buttonIDs []string) error

	// —— admin 角色绑定（判定面 g 行；管理员角色分配）——

	// AdminRoleIDs 读管理员已绑角色 ID 集。
	AdminRoleIDs(ctx context.Context, adminID string) ([]string, error)
	// SetAdminRoles 全量替换（单事务；影响 g 行——调用方发布 reload 事件）。
	RoleExists(ctx context.Context, roleID string) (bool, error)
	// UserPermissionActs 输出管理员角色权限码并集（按钮权限面）。
	UserPermissionActs(ctx context.Context, adminID string) ([]string, error)
	// AllPermissionActs 输出全部登记权限码（super-admin 分支）。
	AllPermissionActs(ctx context.Context) ([]string, error)
	SetAdminRoles(ctx context.Context, adminID string, roleIDs []string) error

	// RouteTree 按管理员已绑角色输出可见菜单（role_menus 并集；super-admin/
	// 通配语义由调用方先判——本方法只做数据面）。
	RouteTree(ctx context.Context, adminID string) ([]Menu, error)
}

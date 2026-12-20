// app_snapshot.go：edge 判定数据装载型内存快照（「edge HMAC 热路径
// 应用快照装载化」销项——受控装载面，非通用 L1 缓存：判定数据全量装载进程内，
// 治理面写路径 commit 后 Reload + Bus 广播，各节点原子替换收敛。先例=IPEngine
// / rbac Casbin：安全判定数据不进通用缓存平面，由模块自持快照，
// 不触「安全数据永不 L1」禁令。
//
// 快照内容（一次全量装载、不可变；sync/atomic.Pointer 原子替换）：
//   - gw_apps 全量（含 status/限流/quota/IP 组集 + 装载期解密的 secret）——
//     禁用行同样装载（edge ②③ 步要区分 18101 未找到 / 18102 已停用）；
//   - gw_app_scopes（app→授权 scopes，按 scope 排序对齐原 AppScopes 查询）；
//   - gw_apis（status=1——原 byMethodPath 过滤口径）+ gw_scope_apis×
//     gw_scope_groups（granted=是否存在任一白名单行；required=启用组 code 集）。
//
// 失败语义：查询/扫描/解析失败 → Reload 返回错误且**保留旧快照**（调用方
// 告警）；secret 解密失败不整批拒绝——该 app 记为不可用，验签恒 18103（与
// 原逐请求解密失败语义逐字节一致），避免一行坏数据拖垮全量网关。
package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/netyilei/netyadmin/internal/kernel/database"
	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/modules/gw/domain"
)

// errSnapshotNotLoaded 是快照未装载哨兵（edge 映射既有 18xxx/503 fail-closed）。
var errSnapshotNotLoaded = errors.New("gw: app snapshot not loaded")

// apiSnapshotKey 是字面 API 精确索引复合键（结构体键避免拼接字符串分配）。
type apiSnapshotKey struct {
	method string
	path   string
}

// loadedApp 是快照内单个应用（app 值 + 授权 scopes + 解密后 secret）。
type loadedApp struct {
	app       domain.App
	scopes    []string
	secret    []byte
	secretErr string // 非空=装载期解密失败（该 app 验签恒 18103）
}

// loadedAPI 是快照内单个登记 API 的判定数据。
type loadedAPI struct {
	api      domain.Api
	granted  bool     // 是否存在任一白名单行（不论组状态——F8 区分未配置/全禁用）
	required []string // 启用组 code 集（原 JOIN status=1 口径）
}

// apiSegment 是登记路径的一段：literal 精确匹配，param（`{id}`）匹配任意
// 非空单段路径。网关登记路径使用 OpenAPI 模板（`/inbox/{id}/read`），实际
// 请求路径为 `/inbox/01ABC/read`，不能做整串精确匹配。
type apiSegment struct {
	literal string
	param   bool
}

type apiRoute struct {
	method  string
	segs    []apiSegment
	literal int // 字面段数（精确优先—用于模板排序）
	entry   *loadedAPI
}

// apiIndex 是 method+path 登记索引：字面路径精确哈希命中，模板路径按段匹配。
type apiIndex struct {
	exact     map[apiSnapshotKey]*loadedAPI // 无参数路径精确索引
	templates []apiRoute                    // 参数模板（字面段多者优先）
}

func compileAPIPath(path string) []apiSegment {
	trimmed := strings.TrimPrefix(path, "/")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "/")
	segs := make([]apiSegment, 0, len(parts))
	for _, part := range parts {
		if len(part) >= 3 && strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			segs = append(segs, apiSegment{param: true})
			continue
		}
		segs = append(segs, apiSegment{literal: part})
	}
	return segs
}

func newAPIIndex(entries []*loadedAPI) apiIndex {
	idx := apiIndex{exact: make(map[apiSnapshotKey]*loadedAPI, len(entries))}
	for _, e := range entries {
		segs := compileAPIPath(e.api.Path)
		hasParam := false
		literals := 0
		for _, seg := range segs {
			if seg.param {
				hasParam = true
			} else {
				literals++
			}
		}
		method := normalizeAPIMethod(e.api.Method)
		if !hasParam {
			idx.exact[apiSnapshotKey{method: method, path: e.api.Path}] = e
			continue
		}
		idx.templates = append(idx.templates, apiRoute{
			method: method, segs: segs, literal: literals, entry: e,
		})
	}
	// 字面段多者优先（/users/me 优先于 /users/{id}）；同分按路径字典序稳定。
	sort.Slice(idx.templates, func(i, j int) bool {
		if idx.templates[i].literal != idx.templates[j].literal {
			return idx.templates[i].literal > idx.templates[j].literal
		}
		if idx.templates[i].method != idx.templates[j].method {
			return idx.templates[i].method < idx.templates[j].method
		}
		return idx.templates[i].entry.api.Path < idx.templates[j].entry.api.Path
	})
	return idx
}

func normalizeAPIMethod(method string) string {
	for i := 0; i < len(method); i++ {
		if method[i] >= 'a' && method[i] <= 'z' {
			return strings.ToUpper(method)
		}
	}
	return method
}

func (idx *apiIndex) match(method, path string) (loadedAPI, bool) {
	upper := normalizeAPIMethod(method)
	if e, ok := idx.exact[apiSnapshotKey{method: upper, path: path}]; ok {
		return *e, true
	}
	for i := range idx.templates {
		r := &idx.templates[i]
		if r.method == upper && matchAPITemplate(r.segs, path) {
			return *r.entry, true
		}
	}
	return loadedAPI{}, false
}

// matchAPITemplate 按段比较登记模板与实际 path（零分配：不 Split、不构造
// segment 切片——网关热路径每请求都走）。
func matchAPITemplate(segs []apiSegment, path string) bool {
	if len(segs) == 0 || len(path) == 0 || path[0] != '/' {
		return false
	}
	pos := 1
	for i, seg := range segs {
		if pos >= len(path) {
			return false // 段数不足（含尾斜杠空段）
		}
		end := len(path)
		if slash := strings.IndexByte(path[pos:], '/'); slash >= 0 {
			end = pos + slash
		}
		part := path[pos:end]
		if part == "" {
			return false
		}
		if seg.param {
			if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
				return false
			}
		} else if part != seg.literal {
			return false
		}
		if end == len(path) {
			return i == len(segs)-1
		}
		pos = end + 1
	}
	return false
}

// appSnapshot 是一次装载完成的不可变判定数据集。
type appSnapshot struct {
	apps map[string]*loadedApp // key=app_key
	apis apiIndex
}

// AppSnapshot 是 edge 判定快照持有者（Reload 全量替换；读取零 IO）。
type AppSnapshot struct {
	aesKey []byte // App secret 解密钥（Service 构造注入）
	// reloadMu 串行化装载（P2-C：写路径 changed/Bus 订阅/周期对账并发 Reload——
	// 非串行时旧装载可能后写覆盖新装载；装载为低频 5 条 SELECT，串行成本可接受）。
	reloadMu sync.Mutex
	snap     atomic.Pointer[appSnapshot]
}

// NewAppSnapshot 创建（未 Reload 时读取返回 errSnapshotNotLoaded——
// edge fail-closed，与 DB 不可达时既有 18xxx 语义一致）。
func NewAppSnapshot(aesKey []byte) *AppSnapshot { return &AppSnapshot{aesKey: aesKey} }

// Loaded 报告快照是否已装载（诊断/测试面）。
func (s *AppSnapshot) Loaded() bool { return s.snap.Load() != nil }

// Reload 全量装载并原子替换（失败保留旧快照——调用方告警；初始装载失败=
// 快照 nil，edge fail-closed 直至下次变更事件/重试）。
// 装载入口互斥串行（reloadMu）：并发 Reload 的旧装载不得后写覆盖新装载；
// repo=应用行读取面（adapters.Repo 同包 scan 复用——消除与 repo.go 的逐字重复）。
func (s *AppSnapshot) Reload(ctx context.Context, pool *database.Pool, repo domain.Repo) error {
	if pool == nil {
		return errors.New("gw: nil pool")
	}
	if repo == nil {
		return errors.New("gw: nil repo")
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	snap, err := s.load(ctx, pool, repo)
	if err != nil {
		return err
	}
	s.snap.Store(snap)
	return nil
}

// load 执行全量查询并组装快照（任何一步失败整批失败，旧快照不被替换）。
// 组字典先装载：应用授权 scopes 只取启用组（停用组=暂停该组授权面，与
// validateScopes / loadScopeGrants 同口径——授权面按 code 引用组）。
func (s *AppSnapshot) load(ctx context.Context, pool *database.Pool, repo domain.Repo) (*appSnapshot, error) {
	apps, appsByID, err := s.loadApps(ctx, repo)
	if err != nil {
		return nil, err
	}
	groups, err := loadScopeGroups(ctx, pool)
	if err != nil {
		return nil, err
	}
	enabledCodes := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if g.enabled {
			enabledCodes[g.code] = struct{}{}
		}
	}
	if err := loadAppScopes(ctx, pool, appsByID, enabledCodes); err != nil {
		return nil, err
	}
	granted, required, err := loadScopeGrants(ctx, pool, groups)
	if err != nil {
		return nil, err
	}
	apis, err := loadAPIs(ctx, pool, granted, required)
	if err != nil {
		return nil, err
	}
	return &appSnapshot{apps: apps, apis: apis}, nil
}

// loadApps ① gw_apps 全量（含禁用行）+ 装载期 secret 解密。行读取走
// repo.ListAllForSnapshot（adapters 复用 appCols/scanApp——J-1 消除跨层重复）。
func (s *AppSnapshot) loadApps(ctx context.Context, repo domain.Repo) (
	map[string]*loadedApp, map[string]*loadedApp, error) {

	appsRows, err := repo.ListAllForSnapshot(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("gw: snapshot load apps: %w", err)
	}
	apps := make(map[string]*loadedApp, len(appsRows))
	byID := make(map[string]*loadedApp, len(appsRows))
	for _, a := range appsRows {
		entry := &loadedApp{app: a}
		if secret, derr := primitives.DecryptAESGCM(s.aesKey, a.AppSecretEnc); derr != nil {
			entry.secretErr = derr.Error()
		} else {
			entry.secret = secret
		}
		apps[a.AppKey] = entry
		byID[a.ID] = entry
	}
	return apps, byID, nil
}

// loadAppScopes ② gw_app_scopes（顺序对齐原 AppScopes ORDER BY scope；仅启用
// 组 code——停用组的授权不进入判定面）。
func loadAppScopes(ctx context.Context, pool *database.Pool, appsByID map[string]*loadedApp,
	enabledCodes map[string]struct{}) error {
	rows, err := pool.Query(ctx, `SELECT app_id, scope FROM gw_app_scopes ORDER BY app_id, scope`)
	if err != nil {
		return fmt.Errorf("gw: snapshot load app scopes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var appID, scope string
		if err := rows.Scan(&appID, &scope); err != nil {
			return fmt.Errorf("gw: snapshot scan app scope: %w", err)
		}
		if _, ok := enabledCodes[scope]; !ok {
			continue
		}
		if e, ok := appsByID[appID]; ok {
			e.scopes = append(e.scopes, scope)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("gw: snapshot iterate app scopes: %w", err)
	}
	return nil
}

// groupMeta 是 required scopes 反查所需的组口径。
type groupMeta struct {
	code    string
	enabled bool
}

// loadScopeGroups ③ scope 组字典（id→code/status）。
func loadScopeGroups(ctx context.Context, pool *database.Pool) (map[string]groupMeta, error) {
	rows, err := pool.Query(ctx, `SELECT id, code, status FROM gw_scope_groups`)
	if err != nil {
		return nil, fmt.Errorf("gw: snapshot load scope groups: %w", err)
	}
	defer rows.Close()
	groups := make(map[string]groupMeta, 16)
	for rows.Next() {
		var id, code string
		var status int16
		if err := rows.Scan(&id, &code, &status); err != nil {
			return nil, fmt.Errorf("gw: snapshot scan scope group: %w", err)
		}
		groups[id] = groupMeta{code: code, enabled: domain.Status(status) == domain.StatusEnabled}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("gw: snapshot iterate scope groups: %w", err)
	}
	return groups, nil
}

// loadScopeGrants ④ scope→API 白名单：granted=原始行数（含禁用组行——
// 区分「未配置白名单」与「白名单存在但组全禁用」）；required=启用组 code 集。
func loadScopeGrants(ctx context.Context, pool *database.Pool, groups map[string]groupMeta) (
	map[string]bool, map[string][]string, error) {

	rows, err := pool.Query(ctx, `SELECT scope_id, api_id FROM gw_scope_apis`)
	if err != nil {
		return nil, nil, fmt.Errorf("gw: snapshot load scope apis: %w", err)
	}
	defer rows.Close()
	granted := make(map[string]bool, 64)
	codeSets := make(map[string]map[string]struct{}, 64)
	for rows.Next() {
		var scopeID, apiID string
		if err := rows.Scan(&scopeID, &apiID); err != nil {
			return nil, nil, fmt.Errorf("gw: snapshot scan scope api: %w", err)
		}
		granted[apiID] = true
		g, ok := groups[scopeID]
		if !ok || !g.enabled {
			continue
		}
		set := codeSets[apiID]
		if set == nil {
			set = make(map[string]struct{}, 2)
			codeSets[apiID] = set
		}
		set[g.code] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("gw: snapshot iterate scope apis: %w", err)
	}
	required := make(map[string][]string, len(codeSets))
	for apiID, set := range codeSets {
		codes := make([]string, 0, len(set))
		for code := range set {
			codes = append(codes, code)
		}
		sort.Strings(codes) // 集合序无关判定——固定序便于断言/排障
		required[apiID] = codes
	}
	return granted, required, nil
}

// loadAPIs ⑤ gw_apis 启用行（原 byMethodPath status=1 口径）。
func loadAPIs(ctx context.Context, pool *database.Pool,
	granted map[string]bool, required map[string][]string) (apiIndex, error) {

	rows, err := pool.Query(ctx, `SELECT id, method, path, name, grp, description, status,
		created_at, updated_at FROM gw_apis WHERE status = 1`)
	if err != nil {
		return apiIndex{}, fmt.Errorf("gw: snapshot load apis: %w", err)
	}
	defer rows.Close()
	entries := make([]*loadedAPI, 0, 64)
	for rows.Next() {
		var v domain.Api
		var status int16
		if err := rows.Scan(&v.ID, &v.Method, &v.Path, &v.Name, &v.Grp, &v.Description,
			&status, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return apiIndex{}, fmt.Errorf("gw: snapshot scan api: %w", err)
		}
		v.Status = domain.Status(status)
		entries = append(entries, &loadedAPI{
			api:      v,
			granted:  granted[v.ID],
			required: required[v.ID],
		})
	}
	if err := rows.Err(); err != nil {
		return apiIndex{}, fmt.Errorf("gw: snapshot iterate apis: %w", err)
	}
	return newAPIIndex(entries), nil
}

// —— 读取面（零 IO；返回副本——快照不可变，内部切片不外泄）——

// AppByKey 按 appKey 取判定快照（app + 授权 scopes；未找到 → domain.ErrNotFound）。
func (s *AppSnapshot) AppByKey(appKey string) (domain.App, []string, error) {
	snap := s.snap.Load()
	if snap == nil {
		return domain.App{}, nil, errSnapshotNotLoaded
	}
	e, ok := snap.apps[appKey]
	if !ok {
		return domain.App{}, nil, domain.ErrNotFound
	}
	return cloneApp(e.app), append([]string(nil), e.scopes...), nil
}

// App 按 appKey 取应用行（面级访问控制消费——scopes 不需要）。
func (s *AppSnapshot) App(appKey string) (domain.App, error) {
	snap := s.snap.Load()
	if snap == nil {
		return domain.App{}, errSnapshotNotLoaded
	}
	e, ok := snap.apps[appKey]
	if !ok {
		return domain.App{}, domain.ErrNotFound
	}
	return cloneApp(e.app), nil
}

// Secret 按 appKey 取 HMAC 明文密钥（装载期解密失败 → 该 app 恒错误=18103）。
func (s *AppSnapshot) Secret(appKey string) ([]byte, error) {
	snap := s.snap.Load()
	if snap == nil {
		return nil, errSnapshotNotLoaded
	}
	e, ok := snap.apps[appKey]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if e.secret == nil {
		return nil, fmt.Errorf("gw: app %s secret unavailable at snapshot load: %s", appKey, e.secretErr)
	}
	return append([]byte(nil), e.secret...), nil
}

// MatchAPI 按 method+path 匹配登记 API（method 大写归一——原查询 ToUpper 口径；
// 字面路径精确命中，`{param}` 模板按段匹配；未登记 → domain.ErrNotFound=18401）。
func (s *AppSnapshot) MatchAPI(method, path string) (domain.Api, []string, bool, error) {
	snap := s.snap.Load()
	if snap == nil {
		return domain.Api{}, nil, false, errSnapshotNotLoaded
	}
	e, ok := snap.apis.match(method, path)
	if !ok {
		return domain.Api{}, nil, false, domain.ErrNotFound
	}
	return e.api, append([]string(nil), e.required...), e.granted, nil
}

// cloneApp 复制应用行（IPGroupIDs 切片不外泄——防止调用方改写快照内容）。
func cloneApp(a domain.App) domain.App {
	a.IPGroupIDs = append([]string(nil), a.IPGroupIDs...)
	return a
}

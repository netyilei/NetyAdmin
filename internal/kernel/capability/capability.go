//go:generate node ../../../scripts/gen/capabilities.mjs

// Package capability 是能力目录与部署 Profile 的运行期解析器
// （单一事实源=contracts/capabilities.yaml + contracts/profiles.yaml，经
// scripts/gen/capabilities.mjs 生成 Go 镜像）。
//
// 语义：
//   - deployment.profile 为空 = legacy 模式（沿用既有模块开关，诊断照常给出
//     能力启停事实；不因未显式选 Profile 而改变默认行为）；
//   - deployment.profile 非空 = profile 模式：modules/capabilities 来自 Profile
//     预设（deployment.modules/capabilities 非空时覆盖），启动期解析依赖并
//     fail-fast（未知 Profile/能力、provider 模块未启用、required 缺失链）；
//   - 禁用能力不初始化、对应端口不 Expose；可选依赖缺失进 diagnostics.noop_ports。
package capability

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// 内核常驻模块 token（无 Manifest/不参与 Options 注册，但能力 requires 可引用）。
var kernelModules = map[string]bool{"scheduler": true}

// 基座模块/接入面 token（profile.modules 拼写校验白名单；能力目录 provider
// 动态并入，支持下游 cdn 等扩展模块）。
var baseModuleTokens = map[string]bool{
	"identity": true, "rbac": true, "configcenter": true, "audit": true,
	"storage": true, "message": true, "users": true, "realtime": true,
	"content": true, "gw": true, "scheduler": true,
	"adminapi": true, "clientapi": true, "ops": true,
}

func knownModuleToken(name string) bool {
	if baseModuleTokens[name] {
		return true
	}
	for _, def := range catalog {
		if def.Provider == name {
			return true
		}
	}
	return false
}

// 核心模块：任何 profile 必须显式包含（组合根这些模块存在硬依赖）。
var coreModules = []string{"identity", "rbac", "configcenter", "audit", "adminapi"}

// Options 是启动期选择输入（来自 config.Deployment）。
type Options struct {
	Profile      string   // "" = legacy；否则 lean|standard|full|custom/下游自定义
	Modules      []string // 非空覆盖 Profile.Modules
	Capabilities []string // 非空覆盖 Profile.Capabilities
}

// Status 是单个能力的解析结果（诊断数据面）。
type Status struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Kind     string `json:"kind"`
	Enabled  bool   `json:"enabled"`
	Reason   string `json:"reason,omitempty"`
}

// Plan 是启动期能力/Profile 解析结果（诊断/装配门禁共用）。
type Plan struct {
	Mode            string   `json:"mode"` // legacy | profile
	Profile         string   `json:"profile"`
	Modules         []string `json:"modules"`
	Capabilities    []Status `json:"capabilities"`
	OptionalMissing []string `json:"optional_missing,omitempty"`
	NoopPorts       []string `json:"noop_ports,omitempty"`

	selected map[string]bool
	modules  map[string]bool
}

// Resolve 解析 profile/modules/capabilities 选择并校验能力目录内部依赖。
// 模块实际可用性（config 开关）由 ApplyModuleAvailability 在装配后校验。
func Resolve(opts Options) (*Plan, error) {
	if strings.TrimSpace(opts.Profile) == "" {
		return &Plan{Mode: "legacy", Profile: "custom", selected: map[string]bool{}, modules: map[string]bool{}}, nil
	}
	prof, ok := profileCatalog[opts.Profile]
	if !ok {
		return nil, fmt.Errorf("capability: unknown profile %q (available: %s)", opts.Profile, strings.Join(ProfileNames(), ", "))
	}
	mods := prof.Modules
	if len(opts.Modules) > 0 {
		mods = opts.Modules
	}
	caps := prof.Capabilities
	if len(opts.Capabilities) > 0 {
		caps = opts.Capabilities
	}
	p := &Plan{
		Mode:     "profile",
		Profile:  opts.Profile,
		Modules:  append([]string(nil), mods...),
		selected: map[string]bool{},
		modules:  map[string]bool{},
	}
	for _, m := range mods {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if !knownModuleToken(m) {
			return nil, fmt.Errorf("capability: unknown module %q in profile %q", m, opts.Profile)
		}
		p.modules[m] = true
	}
	// 核心模块必须显式启用（否则组合根硬依赖缺失，启动期即报错）。
	var missingCore []string
	for _, m := range coreModules {
		if !p.modules[m] {
			missingCore = append(missingCore, m)
		}
	}
	if len(missingCore) > 0 {
		return nil, fmt.Errorf("capability: profile %q must include core modules %s", opts.Profile, strings.Join(missingCore, ", "))
	}
	// clientapi 的访问控制依赖 gw 快照；无 gw 时不允许启用 clientapi。
	if p.modules["clientapi"] && !p.modules["gw"] {
		return nil, fmt.Errorf("capability: profile %q includes clientapi but not gw (client access control requires gateway)", opts.Profile)
	}
	for _, raw := range caps {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := catalog[id]; !ok {
			return nil, fmt.Errorf("capability: unknown capability %q", id)
		}
		p.selected[id] = true
	}
	// 目录内部依赖校验：capability requires 另一 capability 或 module。
	selectedIDs := p.SelectedCapabilities()
	for _, id := range selectedIDs {
		def := catalog[id]
		if def.Provider != "" && !p.moduleActiveForCap(def.Provider) {
			return nil, fmt.Errorf("capability: %q requires provider module %q (not in profile %q modules)", id, def.Provider, opts.Profile)
		}
		for _, req := range def.Requires {
			if _, isCap := catalog[req]; isCap {
				if !p.selected[req] {
					return nil, fmt.Errorf("capability: %q requires capability %q (not selected in profile %q)", id, req, opts.Profile)
				}
				continue
			}
			if !p.moduleActiveForCap(req) {
				return nil, fmt.Errorf("capability: %q requires module %q (not in profile %q modules)", id, req, opts.Profile)
			}
		}
	}
	return p, nil
}

func (p *Plan) moduleActiveForCap(name string) bool {
	return kernelModules[name] || p.modules[name]
}

// ModuleEnabled 是模块/接入面装配门：legacy 始终 true；profile 模式按选中的
// modules 列表（内核常驻模块如 scheduler 始终可用）。
func (p *Plan) ModuleEnabled(name string) bool {
	if p.Mode != "profile" {
		return true
	}
	if kernelModules[name] {
		return true
	}
	return p.modules[name]
}

// CapabilityEnabled 报告能力是否启用：profile 模式按选中的能力集合；
// legacy 模式沿用既有装配，所有已登记能力视为启用（不改变旧配置行为）；
// 未登记 ID 恒 false（防拼写错误在 legacy 被静默放行）。
func (p *Plan) CapabilityEnabled(id string) bool {
	if p == nil {
		return false
	}
	if _, ok := catalog[id]; !ok {
		return false
	}
	if p.Mode != "profile" {
		return true
	}
	return p.selected[id]
}

// AnyCapabilityEnabled 任一能力启用（组合根模块/子面门禁共用）。
func (p *Plan) AnyCapabilityEnabled(ids ...string) bool {
	for _, id := range ids {
		if p.CapabilityEnabled(id) {
			return true
		}
	}
	return false
}

// SelectedCapabilities 返回排序后的已选能力 ID。
func (p *Plan) SelectedCapabilities() []string {
	out := make([]string, 0, len(p.selected))
	for id := range p.selected {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ApplyModuleAvailability 在模块装配完成后校验实际可用模块（config 开关可能
// 关闭 profile 选中的模块）并按目录生成完整状态（含未选/未启用原因）。
func (p *Plan) ApplyModuleAvailability(active map[string]bool) error {
	actual := make(map[string]bool, len(active)+1)
	for k, v := range active {
		actual[k] = v
	}
	actual["scheduler"] = p.ModuleEnabled("scheduler")
	avail := func(m string) bool { return kernelModules[m] || actual[m] }

	if p.Mode == "profile" {
		var errs []error
		for _, id := range p.SelectedCapabilities() {
			def := catalog[id]
			if def.Provider != "" && !avail(def.Provider) {
				errs = append(errs, fmt.Errorf("capability %q: provider module %q not active (disabled by config?)", id, def.Provider))
			}
			for _, req := range def.Requires {
				if _, isCap := catalog[req]; isCap {
					if !p.selected[req] {
						errs = append(errs, fmt.Errorf("capability %q requires capability %q (not selected)", id, req))
					}
					continue
				}
				if !avail(req) {
					errs = append(errs, fmt.Errorf("capability %q requires module %q (not active)", id, req))
				}
			}
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
	}
	// 生成完整能力状态表（全部目录项：enabled/reason）。
	ids := make([]string, 0, len(catalog))
	for id := range catalog {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	statuses := make([]Status, 0, len(ids))
	for _, id := range ids {
		def := catalog[id]
		st := Status{ID: id, Provider: def.Provider, Kind: def.Kind}
		if p.Mode == "profile" {
			if !p.selected[id] {
				st.Reason = "not-selected"
				statuses = append(statuses, st)
				continue
			}
			st.Enabled = true
			if def.Provider != "" && !avail(def.Provider) {
				st.Enabled = false
				st.Reason = "provider-not-enabled"
			}
			for _, req := range def.Requires {
				if _, isCap := catalog[req]; isCap {
					if !p.selected[req] {
						st.Enabled = false
						st.Reason = "dependency-not-selected"
						break
					}
				} else if !avail(req) {
					st.Enabled = false
					st.Reason = "dependency-not-enabled"
					break
				}
			}
			statuses = append(statuses, st)
			continue
		}
		// legacy：默认能力且 provider 实际启用才视为 enabled（不报错，诊断事实）。
		enabled := def.Default && (def.Provider == "" || avail(def.Provider))
		if enabled {
			for _, req := range def.Requires {
				if _, isCap := catalog[req]; isCap {
					if d2 := catalog[req]; !d2.Default {
						enabled = false
						break
					}
				} else if !avail(req) {
					enabled = false
					break
				}
			}
		}
		st.Enabled = enabled
		switch {
		case !def.Default:
			st.Reason = "disabled-by-default"
		case !enabled:
			st.Reason = "provider-or-dependency-not-enabled"
		}
		statuses = append(statuses, st)
	}
	p.Capabilities = statuses
	return nil
}

// ValidatePorts 校验 profile 选中能力声明的端口都已在 Registry.Services Expose
// （防 Manifest/能力契约漂移导致能力看似开启实际端口缺失）。
func (p *Plan) ValidatePorts(exposed map[string]bool) error {
	if p.Mode != "profile" {
		return nil
	}
	var errs []error
	for _, id := range p.SelectedCapabilities() {
		def := catalog[id]
		for _, port := range def.Ports {
			if !exposed[port] {
				errs = append(errs, fmt.Errorf("capability %q: port %q not exposed (provider module disabled or Manifest drift)", id, port))
			}
		}
	}
	return errors.Join(errs...)
}

// SetOptionalMissing 记录装配期缺失的可选依赖模块，并派生 no-op 端口诊断清单
// （可选依赖模块在能力目录中声明的 provider 端口即降级为 noop）。
func (p *Plan) SetOptionalMissing(deps []string) {
	uniq := map[string]bool{}
	for _, d := range deps {
		if d = strings.TrimSpace(d); d != "" {
			uniq[d] = true
		}
	}
	missing := make([]string, 0, len(uniq))
	for d := range uniq {
		missing = append(missing, d)
	}
	sort.Strings(missing)
	p.OptionalMissing = missing
	noop := map[string]bool{}
	for _, def := range catalog {
		if uniq[def.Provider] {
			for _, port := range def.Ports {
				noop[port] = true
			}
		}
	}
	ports := make([]string, 0, len(noop))
	for port := range noop {
		ports = append(ports, port)
	}
	sort.Strings(ports)
	p.NoopPorts = ports
}

// ProfileNames 返回已登记 Profile 名（排序）。
func ProfileNames() []string {
	out := make([]string, 0, len(profileCatalog))
	for name := range profileCatalog {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

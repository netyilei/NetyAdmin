// engine.go：限流策略引擎——命名策略注册表 + 维度键 +
// coordination 执行（滑动窗口 Lua + contracts 失败模式镜像）。
//
// 分工：策略名/失败模式的唯一事实源在 contracts/state-policies.yaml
// coordination.rate_limit.policies（镜像校验 + CI check-contracts-mirror
// 对偶）；本引擎只补「维度 × 限额 × 窗口」的装配面，未登记名一律 fail-closed。
// 算法：coord 路径=滑动窗口（Lua；tech-stack §9 已否固定窗口库）；进程内
// 回退（single 无 Redis）=固定窗口计数 + LRU 最旧淘汰（内存/键 O(1)）。
package ratelimit

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/security/primitives"
	"github.com/netyilei/netyadmin/internal/kernel/state/coordination"
)

// Dimension 是限流维度（键提取由调用方完成——kernel 不 import gin）。
type Dimension string

const (
	DimensionIP    Dimension = "ip"    // 客户端 IP（transport ClientIP）
	DimensionUser  Dimension = "user"  // Principal ID（ctx）
	DimensionApp   Dimension = "app"   // App ID（网关）
	DimensionRoute Dimension = "route" // 路由模板
	DimensionAll   Dimension = "global"
)

// ErrDenied/ErrUnavailable 别名（调用方统一 errors.Is 判定；语义实义在）。
var (
	ErrDenied      = coordination.ErrDenied      // 超限（→10007 429 retryable）
	ErrUnavailable = coordination.ErrUnavailable // 不可用且 fail-closed（→10010）
)

// Policy 是一条命名策略的装配声明。
type Policy struct {
	Name      string        `json:"name"`      // 必须已登记 contracts rate_limit.policies
	Dimension Dimension     `json:"dimension"` // 维度
	Limit     int           `json:"limit"`     // 窗口内允许次数（>0）
	Window    time.Duration `json:"window"`    // 窗口（>0）
}

// Engine 是策略注册表（构造后 Register 完成；Allow 只读分发）。
type Engine struct {
	coord    *coordination.Coordination
	local    *localLimiter
	mu       sync.RWMutex
	policies map[string]Policy
}

// NewEngine 创建（coord 执行面：Redis 滑动窗口；coord=nil 表示 single 拓扑
// 启动期无 Redis → 进程内本地固定窗口回退，仍执行限流而非直通）。
// clocks 可注入 primitives.Clock（测试/统一时钟；缺省 SystemClock）。
func NewEngine(coord *coordination.Coordination, clocks ...primitives.Clock) *Engine {
	var clk primitives.Clock = primitives.SystemClock{}
	if len(clocks) > 0 && clocks[0] != nil {
		clk = clocks[0]
	}
	return &Engine{coord: coord, local: newLocalLimiter(clk), policies: map[string]Policy{}}
}

// localBucket 是进程内限流桶（single 无 Redis 回退）：固定窗口计数——内存
// O(1)/键（只存计数与窗口起点，不存每击时间戳；滑动窗口在限值大的策略下
// 每键最多存 limit 个时间戳，高基数下内存无界）。
type localBucket struct {
	key         string
	window      time.Duration
	windowStart time.Time
	count       int
}

// localLimiter 是 single 无 Redis 时的进程内固定窗口限流（资源有界）。
// 硬容量按最久未使用（LRU）淘汰：活跃键的计数不被随机裁撤清零（旧实现在
// map 上任意删键——高基数洪泛可把攻击者自己的计数随机清掉=绕过限流）。
type localLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	hits      map[string]*list.Element // key → *localBucket 节点
	order     *list.List               // 最久未使用在前，最近使用在后
	calls     int
	lastSweep time.Time
}

const (
	localRateSweepEvery   = 1024
	localRateSweepMinGap  = time.Second
	localRateMaxKeyChecks = 4096
	localRateHardKeyCap   = 65536
)

func newLocalLimiter(clock primitives.Clock) *localLimiter {
	return &localLimiter{now: clock.Now, hits: map[string]*list.Element{}, order: list.New()}
}

// bucketLocked 取/建键桶并刷新 LRU 位置（调用方持 l.mu）：新键先按硬容量淘汰
// 最久未使用桶；窗口切换或过期即重置计数。
func (l *localLimiter) bucketLocked(key string, now time.Time, window time.Duration) *localBucket {
	if el, ok := l.hits[key]; ok {
		l.order.MoveToBack(el)
		b := el.Value.(*localBucket)
		if b.window != window || now.Sub(b.windowStart) >= window {
			b.window, b.windowStart, b.count = window, now, 0
		}
		return b
	}
	if l.order.Len() >= localRateHardKeyCap {
		front := l.order.Front()
		l.order.Remove(front)
		delete(l.hits, front.Value.(*localBucket).key)
	}
	b := &localBucket{key: key, window: window, windowStart: now}
	l.hits[key] = l.order.PushBack(b)
	return b
}

func (l *localLimiter) allow(key string, limit int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.bucketLocked(key, now, window)
	if b.count >= limit {
		return false
	}
	b.count++
	l.calls++
	if l.calls%localRateSweepEvery == 0 ||
		(l.order.Len() > localRateMaxKeyChecks && now.Sub(l.lastSweep) >= localRateSweepMinGap) {
		l.lastSweep = now
		for el := l.order.Front(); el != nil; {
			next := el.Next()
			b := el.Value.(*localBucket)
			if now.Sub(b.windowStart) >= b.window {
				l.order.Remove(el)
				delete(l.hits, b.key)
			}
			el = next
		}
	}
	return true
}

// Register 注册策略装配（重复名 / 未登记 contracts 名 / 非法参数 → 错误）。
func (e *Engine) Register(p Policy) error {
	if p.Name == "" {
		return errors.New("ratelimit: policy name required")
	}
	if p.Limit <= 0 || p.Window <= 0 {
		return fmt.Errorf("ratelimit: policy %q limit/window must be positive", p.Name)
	}
	switch p.Dimension {
	case DimensionIP, DimensionUser, DimensionApp, DimensionRoute, DimensionAll:
	default:
		return fmt.Errorf("ratelimit: policy %q unknown dimension %q", p.Name, p.Dimension)
	}
	if !coordination.RateLimitPolicyRegistered(p.Name) {
		return fmt.Errorf("ratelimit: policy %q not registered in contracts/state-policies.yaml (fail-closed)", p.Name)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, dup := e.policies[p.Name]; dup {
		return fmt.Errorf("ratelimit: duplicate policy %q", p.Name)
	}
	e.policies[p.Name] = p
	return nil
}

// Allow 判定 dimKey 维度值是否放行（超限 ErrDenied；不可用按 contracts 语义
// fail-open 放行 / fail-closed ErrUnavailable—— 统一决策并计数）。
// 未注册策略名 → 装配错误（拒绝，防裸名绕过注册表）。
func (e *Engine) Allow(ctx context.Context, name, dimKey string) error {
	e.mu.RLock()
	p, ok := e.policies[name]
	e.mu.RUnlock()
	if !ok {
		return fmt.Errorf("ratelimit: policy %q not registered (fail-closed)", name)
	}
	if e.coord == nil {
		if !e.local.allow(name+"|"+dimKey, p.Limit, p.Window) {
			return ErrDenied
		}
		return nil
	}
	return e.coord.AllowByPolicy(ctx, name, dimKey, p.Limit, p.Window)
}

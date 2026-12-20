// login_throttle.go：账号维度登录失败锁定——连续失败达到 loginLockThreshold
// 后 loginLockWindow 内拒绝该账号登录（即使密码正确）；成功登录清零。
// 计数走 coordination counter 原语（contracts/state-policies.yaml
// coordination.counter：single=本地回退、multi 不可用 fail-closed→拒登录）；
// coord 未注入（single 无 Redis 开发面）用进程内计数。
package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/state/coordination"
)

const (
	loginLockThreshold = 5                // 窗口内连续失败上限（达到即锁）
	loginLockWindow    = 15 * time.Minute // 计数/锁定窗口
	loginThrottleNS    = "identity/login-fail"
	loginMemMaxKeys    = 4096 // 进程内回退容量上限（开发单机）
)

// loginThrottle 是账号维度失败计数存储（协调面 / 进程内双实现）。
type loginThrottle struct {
	coord *coordination.Coordination
	now   func() time.Time

	mu      sync.Mutex
	mem     map[string]int64
	expires map[string]time.Time
}

func newLoginThrottle(coord *coordination.Coordination) *loginThrottle {
	return &loginThrottle{coord: coord, now: time.Now, mem: map[string]int64{}, expires: map[string]time.Time{}}
}

// throttleKeyOf 账号失败计数键（用户名哈希——键不落原始用户名，定长）。
func throttleKeyOf(username string) string {
	sum := sha256.Sum256([]byte(username))
	return loginThrottleNS + "/" + hex.EncodeToString(sum[:12])
}

// Failures 读取窗口内累计失败数（只读；协调面不可用返回错误=调用方 fail-closed）。
func (t *loginThrottle) Failures(ctx context.Context, username string) (int64, error) {
	key := throttleKeyOf(username)
	if t.coord != nil {
		return t.coord.Counter(ctx, key)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now().After(t.expires[key]) {
		delete(t.mem, key)
		delete(t.expires, key)
		return 0, nil
	}
	return t.mem[key], nil
}

// Fail 记录一次失败（窗口自首次失败起算，窗口内累计）。
func (t *loginThrottle) Fail(ctx context.Context, username string) (int64, error) {
	key := throttleKeyOf(username)
	if t.coord != nil {
		return t.coord.IncrCounter(ctx, key, loginLockWindow)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if now.After(t.expires[key]) {
		if len(t.mem) >= loginMemMaxKeys {
			for k, exp := range t.expires {
				if now.After(exp) {
					delete(t.mem, k)
					delete(t.expires, k)
				}
			}
			if len(t.mem) >= loginMemMaxKeys {
				clear(t.mem)
				clear(t.expires)
			}
		}
		t.mem[key] = 1
		t.expires[key] = now.Add(loginLockWindow)
		return 1, nil
	}
	t.mem[key]++
	return t.mem[key], nil
}

// Clear 成功后清零失败计数（清除失败仅收窄后续锁定窗口，不阻断成功登录）。
func (t *loginThrottle) Clear(ctx context.Context, username string) error {
	key := throttleKeyOf(username)
	if t.coord != nil {
		return t.coord.ResetCounter(ctx, key)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.mem, key)
	delete(t.expires, key)
	return nil
}

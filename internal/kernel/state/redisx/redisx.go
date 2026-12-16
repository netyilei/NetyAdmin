// Package redisx 是基座 Redis 客户端构造唯一入口（addr + db + 快速失败参数）。
//
// 全部平面（coordination / cache L2 / session / bus / captcha / realtime）
// 共用本构造函数，禁止各包自行拼装 redis.Options——配置项（尤其 cfg.Redis.DB）
// 只在单点接线，漏接即全体静默落 DB 0（2026-12-07 缺陷根因：六处构造只收 addr）。
package redisx

import (
	"time"

	"github.com/redis/go-redis/v9"
)

// 快速失败参数：不可用时的行为由各平面 fail-open/fail-closed 策略裁决，
// 客户端不做隐藏重试；1s 级超时避免慢 Redis 拖满请求路径。
const (
	dialTimeout  = 1 * time.Second
	readTimeout  = 1 * time.Second
	writeTimeout = 1 * time.Second
)

// New 创建 Redis 客户端（db=config.redis.db；0=默认库，保持向后兼容）。
func New(addr string, db int) *redis.Client {
	return redis.NewClient(&redis.Options{
		Addr:         addr,
		DB:           db,
		DialTimeout:  dialTimeout,
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
		// go-redis 语义：0=默认 3 次重试；-1 才真正禁用重试。
		MaxRetries: -1,
	})
}

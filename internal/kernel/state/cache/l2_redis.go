// l2_redis.go：go-redis → L2Client 适配（Cache 平面 L2 面）。
package cache

import (
	"context"
	"time"

	"github.com/netyilei/netyadmin/internal/kernel/state/redisx"
	"github.com/redis/go-redis/v9"
)

// NewL2RedisClient 创建适配了 L2Client 的 go-redis 客户端（bootstrap 注入）。
// db=config.redis.db（与全部平面同一库）。
// MaxRetries=-1：L2 失败按一致性模式决策（go-redis 0 表示默认 3 次重试；event/bounded bypass、strong fail），不做隐藏重试。
func NewL2RedisClient(addr string, db int) L2Client {
	return l2Redis{cli: redisx.New(addr, db)}
}

type l2Redis struct {
	cli *redis.Client
}

func (a l2Redis) Get(ctx context.Context, key string) ([]byte, bool, error) {
	b, err := a.cli.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (a l2Redis) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return a.cli.Set(ctx, key, val, ttl).Err()
}

func (a l2Redis) Del(ctx context.Context, keys ...string) error {
	return a.cli.Del(ctx, keys...).Err()
}

func (a l2Redis) Incr(ctx context.Context, key string) (int64, error) {
	return a.cli.Incr(ctx, key).Result()
}

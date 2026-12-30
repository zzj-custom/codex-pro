package repository

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"codex-pro/internal/pkg"
)

type Store struct{ DB *gorm.DB }

func result(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return pkg.Missing
	}
	return err
}

// Cache 定义认证和调度共享的最小缓存操作。Get 用空字符串表示未命中，错误表示缓存不可用。
type Cache interface {
	Get(context.Context, string) (string, error)
	Set(context.Context, string, string, time.Duration) error
	Reserve(context.Context, string, string, time.Duration) (bool, error)
	Remove(context.Context, string, string) error
	Increment(context.Context, string, time.Duration) error
}

type Redis struct {
	Client *redis.Client
	Prefix string
}

func (r Redis) Get(ctx context.Context, k string) (string, error) {
	v, e := r.Client.Get(ctx, r.Prefix+k).Result()
	if errors.Is(e, redis.Nil) {
		return "", nil
	}
	return v, e
}

func (r Redis) Set(ctx context.Context, k, v string, ttl time.Duration) error {
	return r.Client.Set(ctx, r.Prefix+k, v, ttl).Err()
}

func (r Redis) Reserve(ctx context.Context, k, v string, ttl time.Duration) (bool, error) {
	return r.Client.SetNX(ctx, r.Prefix+k, v, ttl).Result()
}

// Remove 以原子比较删除保护后来写入的验证码及已被其他实例重新获得的锁。
func (r Redis) Remove(ctx context.Context, k, v string) error {
	const script = `
		if redis.call("get", KEYS[1]) == ARGV[1] then
			return redis.call("del", KEYS[1])
		end
		return 0`
	return r.Client.Eval(ctx, script, []string{r.Prefix + k}, v).Err()
}

// Increment 使用单条 Lua 脚本完成自增和首次设置 TTL，避免两次 Redis 调用之间中断导致键永久存在。
func (r Redis) Increment(ctx context.Context, k string, ttl time.Duration) error {
	const script = `
		local n = redis.call("incr", KEYS[1])
		if n == 1 then
			redis.call("pexpire", KEYS[1], ARGV[1])
		end
		return n`
	return r.Client.Eval(ctx, script, []string{r.Prefix + k}, ttl.Milliseconds()).Err()
}

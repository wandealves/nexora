package identity

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// Limiter limita tentativas por chave numa janela fixa.
type Limiter interface {
	// Allow conta uma tentativa. Se o limite foi excedido, ok=false e
	// retryAfter indica quando a janela termina.
	Allow(ctx context.Context, key string, limit int, window time.Duration) (ok bool, retryAfter time.Duration, err error)
}

// INCR + PEXPIRE atômicos: a primeira tentativa abre a janela.
var fixedWindow = redis.NewScript(`
local c = redis.call('INCR', KEYS[1])
if c == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
return {c, redis.call('PTTL', KEYS[1])}
`)

type RedisLimiter struct {
	client redis.Scripter
	prefix string
}

// NewRedisLimiter cria o limitador; prefix separa as chaves (ex.: "ratelimit:").
func NewRedisLimiter(client redis.Scripter, prefix string) *RedisLimiter {
	return &RedisLimiter{client: client, prefix: prefix}
}

func (l *RedisLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	res, err := fixedWindow.Run(ctx, l.client, []string{l.prefix + key}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	count, ttl := res[0], time.Duration(res[1])*time.Millisecond
	if count > int64(limit) {
		if ttl <= 0 {
			ttl = window
		}
		return false, ttl, nil
	}
	return true, 0, nil
}

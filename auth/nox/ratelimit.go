// Package nox adapts Ruehrstaat's infrastructure (Redis, Postgres, RstError, security audit log)
// to the interfaces of the octanox auth packages.
package nox

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	noxauth "github.com/sevenitynet/octanox/auth"
)

var _ noxauth.RateLimiter = (*RedisRateLimiter)(nil)

// Counters and blocks get their own prefixes: the connector write limiter in auth/desktop.go
// owns "rate:connector:", and a ":blocked" suffix would let a caller-chosen key (an email)
// name another key's block.
const (
	rateCounterPrefix = "nox:rate:"
	rateBlockPrefix   = "nox:block:"
)

// KEYS[1] counter, KEYS[2] block; ARGV limit, window ms, block ms.
// Returns {allowed, remaining, retry after ms}. A blocked key is rejected without counting.
var reserveScript = redis.NewScript(`
local blocked = redis.call('PTTL', KEYS[2])
if blocked > 0 then
  return {0, 0, blocked}
end
local count = redis.call('INCR', KEYS[1])
if redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
local limit = tonumber(ARGV[1])
if count <= limit then
  return {1, limit - count, 0}
end
local block = tonumber(ARGV[3])
if block > 0 then
  redis.call('SET', KEYS[2], '1', 'PX', block)
  return {0, 0, block}
end
return {0, 0, redis.call('PTTL', KEYS[1])}
`)

// RedisRateLimiter is a fixed-window limiter shared by every API instance.
type RedisRateLimiter struct {
	rdb *redis.Client
}

func NewRedisRateLimiter(rdb *redis.Client) *RedisRateLimiter {
	return &RedisRateLimiter{rdb: rdb}
}

func (l *RedisRateLimiter) Reserve(ctx context.Context, scope, key string, policy noxauth.RatePolicy) (noxauth.RateDecision, error) {
	if policy.Limit <= 0 || policy.Window <= 0 {
		return noxauth.RateDecision{Allowed: true}, nil
	}
	keys := []string{rateCounterPrefix + scope + ":" + key, rateBlockPrefix + scope + ":" + key}
	window := max(policy.Window.Milliseconds(), 1)
	res, err := reserveScript.Run(ctx, l.rdb, keys, policy.Limit, window, policy.BlockDuration.Milliseconds()).Int64Slice()
	if err != nil {
		return noxauth.RateDecision{}, fmt.Errorf("reserve rate limit %s: %w", scope, err)
	}
	if len(res) != 3 {
		return noxauth.RateDecision{}, fmt.Errorf("reserve rate limit %s: unexpected script result %v", scope, res)
	}
	return noxauth.RateDecision{
		Allowed:    res[0] == 1,
		Remaining:  int(res[1]),
		RetryAfter: time.Duration(res[2]) * time.Millisecond,
	}, nil
}

func (l *RedisRateLimiter) Reset(ctx context.Context, scope, key string) error {
	if err := l.rdb.Del(ctx, rateCounterPrefix+scope+":"+key, rateBlockPrefix+scope+":"+key).Err(); err != nil {
		return fmt.Errorf("reset rate limit %s: %w", scope, err)
	}
	return nil
}

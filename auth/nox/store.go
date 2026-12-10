package nox

import (
	"context"
	goerrors "errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	noxauth "github.com/sevenitynet/octanox/auth"
	"github.com/sevenitynet/octanox/auth/totp"
)

var _ totp.ReplayGuard = (*RedisReplayGuard)(nil)

const (
	statePrefix = "nox:state:"
	totpPrefix  = "nox:totp:"
)

// NewStateStore keeps OAuth and ceremony state in Redis; Pop is a GETDEL, so a state is usable once.
func NewStateStore(rdb *redis.Client) *noxauth.FuncStateStore {
	return noxauth.NewFuncStateStore(
		func(ctx context.Context, key, value string, ttl time.Duration) error {
			if err := rdb.Set(ctx, statePrefix+key, value, ttl).Err(); err != nil {
				return fmt.Errorf("store auth state: %w", err)
			}
			return nil
		},
		func(ctx context.Context, key string) (string, error) {
			value, err := rdb.GetDel(ctx, statePrefix+key).Result()
			if goerrors.Is(err, redis.Nil) {
				return "", nil
			}
			if err != nil {
				return "", fmt.Errorf("pop auth state: %w", err)
			}
			return value, nil
		},
	)
}

// RedisReplayGuard remembers used TOTP codes across API instances.
type RedisReplayGuard struct {
	rdb *redis.Client
}

func NewRedisReplayGuard(rdb *redis.Client) *RedisReplayGuard {
	return &RedisReplayGuard{rdb: rdb}
}

func (g *RedisReplayGuard) MarkUsed(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	firstUse, err := g.rdb.SetNX(ctx, totpPrefix+key, "1", ttl).Result()
	if err != nil {
		return false, fmt.Errorf("mark totp code used: %w", err)
	}
	return firstUse, nil
}

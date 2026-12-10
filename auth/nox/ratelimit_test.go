package nox

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	noxauth "github.com/sevenitynet/octanox/auth"
)

func newTestLimiter(t *testing.T) (*RedisRateLimiter, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return NewRedisRateLimiter(rdb), server
}

func TestRedisRateLimiter(t *testing.T) {
	ctx := context.Background()

	t.Run("counts concurrent requests atomically", func(t *testing.T) {
		limiter, _ := newTestLimiter(t)
		policy := noxauth.RatePolicy{Limit: 20, Window: time.Minute}
		var allowed atomic.Int32
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				dec, err := limiter.Reserve(ctx, "login", "user@example.com", policy)
				if err != nil {
					t.Errorf("Reserve() error = %v", err)
					return
				}
				if dec.Allowed {
					allowed.Add(1)
				}
			})
		}
		wg.Wait()
		if got := allowed.Load(); got != 20 {
			t.Fatalf("allowed %d of 50 requests, want 20", got)
		}
	})

	t.Run("blocks after the limit until the block expires", func(t *testing.T) {
		limiter, server := newTestLimiter(t)
		policy := noxauth.RatePolicy{Limit: 2, Window: time.Minute, BlockDuration: 5 * time.Minute}
		for i, want := range []int{1, 0} {
			dec, err := limiter.Reserve(ctx, "login", "a", policy)
			if err != nil || !dec.Allowed || dec.Remaining != want {
				t.Fatalf("request %d: decision %+v, err %v; want allowed with %d remaining", i+1, dec, err, want)
			}
		}
		dec, err := limiter.Reserve(ctx, "login", "a", policy)
		if err != nil || dec.Allowed || dec.RetryAfter != 5*time.Minute {
			t.Fatalf("over the limit: decision %+v, err %v; want blocked for 5m", dec, err)
		}
		if _, err := limiter.Reserve(ctx, "login", "a", policy); err != nil {
			t.Fatal(err)
		}
		if count, _ := server.Get("nox:rate:login:a"); count != "3" {
			t.Fatalf("counter = %q after a blocked request, want 3 (blocked requests are not counted)", count)
		}

		server.FastForward(2 * time.Minute)
		dec, err = limiter.Reserve(ctx, "login", "a", policy)
		if err != nil || dec.Allowed || dec.RetryAfter != 3*time.Minute {
			t.Fatalf("while blocked: decision %+v, err %v; want blocked for the remaining 3m", dec, err)
		}
		if server.Exists("nox:rate:login:a") {
			t.Fatal("the counter outlived its window")
		}

		server.FastForward(3*time.Minute + time.Second)
		dec, err = limiter.Reserve(ctx, "login", "a", policy)
		if err != nil || !dec.Allowed || dec.Remaining != 1 {
			t.Fatalf("after the block: decision %+v, err %v; want a fresh window", dec, err)
		}
	})

	t.Run("without a block duration it waits for the window", func(t *testing.T) {
		limiter, server := newTestLimiter(t)
		policy := noxauth.RatePolicy{Limit: 1, Window: time.Minute}
		if dec, err := limiter.Reserve(ctx, "mfa", "a", policy); err != nil || !dec.Allowed {
			t.Fatalf("first request: decision %+v, err %v", dec, err)
		}
		server.FastForward(20 * time.Second)
		dec, err := limiter.Reserve(ctx, "mfa", "a", policy)
		if err != nil || dec.Allowed || dec.RetryAfter != 40*time.Second {
			t.Fatalf("over the limit: decision %+v, err %v; want blocked for the remaining 40s", dec, err)
		}
	})

	t.Run("reset clears the counter and the block", func(t *testing.T) {
		limiter, _ := newTestLimiter(t)
		policy := noxauth.RatePolicy{Limit: 1, Window: time.Minute, BlockDuration: time.Hour}
		for range 2 {
			if _, err := limiter.Reserve(ctx, "login", "a", policy); err != nil {
				t.Fatal(err)
			}
		}
		if err := limiter.Reset(ctx, "login", "a"); err != nil {
			t.Fatal(err)
		}
		if dec, err := limiter.Reserve(ctx, "login", "a", policy); err != nil || !dec.Allowed {
			t.Fatalf("after reset: decision %+v, err %v; want allowed", dec, err)
		}
	})
}

package media

import (
	"context"
	"testing"
	"time"

	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db/entities"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func setupRateRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	previous := cache.Redis
	cache.Redis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		_ = cache.Redis.Close()
		cache.Redis = previous
	})
	return server
}

func TestUploadRateLimitsMembersOnly(t *testing.T) {
	server := setupRateRedis(t)
	ctx := context.Background()
	member := &entities.User{ID: uuid.New()}
	admin := &entities.User{ID: uuid.New(), IsAdmin: true}

	if quota := QuotaFor(ctx, member); quota.Unlimited || quota.Remaining != uploadsPerHour || quota.ResetsAt != nil {
		t.Fatalf("fresh quota %+v", quota)
	}
	for i := 0; i < uploadsPerHour; i++ {
		if err := CheckUploadRate(ctx, member); err != nil {
			t.Fatalf("upload %d refused", i+1)
		}
	}
	if err := CheckUploadRate(ctx, member); err == nil || err.Code() != ErrUploadRateLimited.Code() {
		t.Fatal("the upload past the limit is accepted")
	}
	quota := QuotaFor(ctx, member)
	if quota.Remaining != 0 || quota.Limit != uploadsPerHour || quota.ResetsAt == nil || time.Until(*quota.ResetsAt) > time.Hour {
		t.Fatalf("used-up quota %+v", quota)
	}

	for i := 0; i < uploadsPerHour*2; i++ {
		if err := CheckUploadRate(ctx, admin); err != nil {
			t.Fatalf("admin upload %d refused", i+1)
		}
	}
	if server.Exists(uploadRateKey(admin.ID)) {
		t.Error("admin uploads are counted")
	}
	if quota := QuotaFor(ctx, admin); !quota.Unlimited {
		t.Errorf("admin quota %+v", quota)
	}

	server.FastForward(time.Hour + time.Second)
	if quota := QuotaFor(ctx, member); quota.Remaining != uploadsPerHour {
		t.Errorf("quota after the hour %+v", quota)
	}
}

package media

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PublicResolver reports whether anyone, including visitors, may see an image of its purpose,
// e.g. because it belongs to a public document.
type PublicResolver func(tx *gorm.DB, mediaID uuid.UUID) (bool, error)

var publicResolvers = map[entities.MediaPurpose]PublicResolver{}

// RegisterPublicResolver is called by the feature owning images of a purpose.
func RegisterPublicResolver(purpose entities.MediaPurpose, resolver PublicResolver) {
	publicResolvers[purpose] = resolver
}

// IsPublic reports whether an image may be served without a signature.
func IsPublic(tx *gorm.DB, asset *entities.MediaAsset) (bool, error) {
	resolver, ok := publicResolvers[asset.Purpose]
	if !ok {
		return false, nil
	}
	return resolver(tx, asset.ID)
}

// URLs are paths relative to the API's /v1/ root; the frontend resolves them against its API base URL.
type URLs struct {
	Thumb    string `json:"thumb"`
	Display  string `json:"display"`
	Original string `json:"original"`
}

// URLsFor returns the paths of every size. Images that are not public carry a signature,
// so only someone who was allowed to load the page that lists them can fetch them.
func URLsFor(id uuid.UUID, public bool, now time.Time) URLs {
	query := ""
	if !public {
		exp, sig := Sign(id, now)
		query = "?" + url.Values{"exp": {exp}, "sig": {sig}}.Encode()
	}
	path := func(v Variant) string { return fmt.Sprintf("media/%s/%s%s", id, v, query) }
	return URLs{Thumb: path(VariantThumb), Display: path(VariantDisplay), Original: path(VariantOriginal)}
}

const uploadsPerHour = 60

func uploadRateKey(userID uuid.UUID) string { return "media:uploads:" + userID.String() }

// CheckUploadRate counts an upload against the user's hourly limit. Admins have no limit and are not counted.
func CheckUploadRate(ctx context.Context, user *entities.User) *errors.RstError {
	if user.IsAdmin || cache.Redis == nil {
		return nil
	}
	key := uploadRateKey(user.ID)
	count, err := cache.Redis.Incr(ctx, key).Result()
	if err != nil {
		return nil
	}
	if count == 1 {
		_ = cache.Redis.Expire(ctx, key, time.Hour).Err()
	}
	if count > uploadsPerHour {
		return ErrUploadRateLimited
	}
	return nil
}

// UploadQuota is what is left of a user's hourly upload limit.
type UploadQuota struct {
	// Admins, and servers without Redis, have no limit; the other fields are then zero.
	Unlimited bool `json:"unlimited"`
	Limit     int  `json:"limit"`
	Remaining int  `json:"remaining"`
	// When the count starts again; null while nothing was uploaded in the current hour.
	ResetsAt *time.Time `json:"resetsAt"`
}

// QuotaFor reports the user's remaining uploads without counting one, so a client can refuse a batch
// that would run into the limit before it starts.
func QuotaFor(ctx context.Context, user *entities.User) UploadQuota {
	if user.IsAdmin || cache.Redis == nil {
		return UploadQuota{Unlimited: true}
	}
	quota := UploadQuota{Limit: uploadsPerHour, Remaining: uploadsPerHour}
	key := uploadRateKey(user.ID)
	count, err := cache.Redis.Get(ctx, key).Int()
	if err != nil {
		return quota // nothing counted yet (redis.Nil), or Redis is down and uploads aren't limited either
	}
	quota.Remaining = max(0, uploadsPerHour-count)
	if ttl, err := cache.Redis.TTL(ctx, key).Result(); err == nil && ttl > 0 {
		resets := time.Now().Add(ttl).UTC().Truncate(time.Second)
		quota.ResetsAt = &resets
	}
	return quota
}

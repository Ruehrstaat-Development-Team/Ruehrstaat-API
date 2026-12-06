package media

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
)

var signingKey []byte

// The URL key is derived from the identity JWT secret, so no extra secret has to be configured.
func initSigning(secret string) error {
	if secret == "" {
		return errors.New("JWT_IDENTITY_SECRET is required to sign image URLs")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("ruehrstaat-media-url-v1"))
	signingKey = mac.Sum(nil)
	return nil
}

// Expiry is rounded to the hour so a page reload within the hour reuses the browser-cached image.
func expiryFor(now time.Time) int64 {
	return now.Truncate(time.Hour).Add(2 * time.Hour).Unix()
}

func signature(id uuid.UUID, exp int64) string {
	mac := hmac.New(sha256.New, signingKey)
	mac.Write([]byte(id.String() + "." + strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Sign returns the query parameters that let the bearer fetch any size of the image for one to two hours.
func Sign(id uuid.UUID, now time.Time) (exp string, sig string) {
	e := expiryFor(now)
	return strconv.FormatInt(e, 10), signature(id, e)
}

// Verify checks a signature from Sign.
func Verify(id uuid.UUID, exp string, sig string, now time.Time) bool {
	if len(signingKey) == 0 || exp == "" || sig == "" {
		return false
	}
	e, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || now.Unix() > e {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(signature(id, e)))
}

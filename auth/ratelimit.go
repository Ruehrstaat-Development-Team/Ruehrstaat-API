package auth

import (
	stdErrors "errors"
	"math"
	"strconv"
	"time"

	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"

	"github.com/gin-gonic/gin"
	noxauth "github.com/sevenitynet/octanox/auth"
)

// limiter counts attempts for every API instance (Redis). Set by InitializeCredentials.
var limiter noxauth.RateLimiter

// rateLimit is one attempt budget: each attempt is reserved atomically before it is checked,
// and an exhausted budget blocks for BlockDuration. Window never exceeds BlockDuration, so a
// block ends when it says it does instead of being renewed by the counter it outlived.
type rateLimit struct {
	scope  string
	policy noxauth.RatePolicy
	err    *errors.RstError
}

var (
	loginAccountLimit   = rateLimit{"login:account", noxauth.RatePolicy{Limit: 5, Window: 30 * time.Minute, BlockDuration: 30 * time.Minute}, ErrLoginRateLimited}
	loginIPLimit        = rateLimit{"login:ip", noxauth.RatePolicy{Limit: 20, Window: 30 * time.Minute, BlockDuration: 30 * time.Minute}, ErrLoginRateLimited}
	registerIPLimit     = rateLimit{"register:ip", noxauth.RatePolicy{Limit: 3, Window: time.Hour, BlockDuration: 2 * time.Hour}, ErrRegistrationRateLimited}
	resetAccountLimit   = rateLimit{"reset:account", noxauth.RatePolicy{Limit: 3, Window: time.Hour, BlockDuration: time.Hour}, ErrPasswordResetRateLimited}
	resetIPLimit        = rateLimit{"reset:ip", noxauth.RatePolicy{Limit: 10, Window: time.Hour, BlockDuration: time.Hour}, ErrPasswordResetRateLimited}
	changePasswordLimit = rateLimit{"password:account", noxauth.RatePolicy{Limit: 5, Window: 30 * time.Minute, BlockDuration: 30 * time.Minute}, ErrLoginRateLimited}
	changeEmailLimit    = rateLimit{"email:account", noxauth.RatePolicy{Limit: 5, Window: 30 * time.Minute, BlockDuration: 30 * time.Minute}, ErrLoginRateLimited}
	// mfaLimit is the TOTP budget. The scope is the login pipeline's per-account one, so codes
	// sent to change credentials and codes sent to sign in share it. Without Redis no code is
	// checked at all: guessing codes must never become unlimited.
	mfaLimit = rateLimit{noxauth.MFARateScopeSub, noxauth.RatePolicy{Limit: 5, Window: 15 * time.Minute, BlockDuration: 15 * time.Minute, FailClosed: true}, ErrUserOtpRateLimited}
)

// reserve counts one attempt for key. Over the budget it answers with the budget's error and sets
// Retry-After. A Redis failure lets the attempt through unless the policy fails closed.
func (l rateLimit) reserve(c *gin.Context, key string) *errors.RstError {
	decision, err := limiter.Reserve(c.Request.Context(), l.scope, key, l.policy)
	if err != nil {
		_ = c.Error(err)
		if l.policy.FailClosed {
			return l.err
		}
		return nil
	}
	if !decision.Allowed {
		setRetryAfter(c, decision.RetryAfter)
		return l.err
	}
	return nil
}

// reset clears the budget after a success.
func (l rateLimit) reset(c *gin.Context, key string) {
	if err := limiter.Reset(c.Request.Context(), l.scope, key); err != nil {
		_ = c.Error(err)
	}
}

func setRetryAfter(c *gin.Context, after time.Duration) {
	if after > 0 {
		c.Header("Retry-After", strconv.Itoa(max(int(math.Ceil(after.Seconds())), 1)))
	}
}

// clientIPKey groups IPv6 clients by /64, so rotating addresses do not get fresh budgets.
func clientIPKey(c *gin.Context) string {
	return noxauth.NormalizeRateLimitIP(c.ClientIP())
}

// ReserveRegistrationAttempt counts a registration from the client's IP.
func ReserveRegistrationAttempt(c *gin.Context) *errors.RstError {
	if err := registerIPLimit.reserve(c, clientIPKey(c)); err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventRegistrationRateLimit, IPAddress: c.ClientIP(), Success: false, ErrorReason: "rate_limited"})
		return err
	}
	return nil
}

// ReservePasswordResetRequest counts a reset mail request for the email and for the client's IP.
func ReservePasswordResetRequest(c *gin.Context, email string) *errors.RstError {
	if err := resetIPLimit.reserve(c, clientIPKey(c)); err != nil {
		return err
	}
	return resetAccountLimit.reserve(c, NormalizeEmail(email))
}

// noxError maps an error of the octanox login pipeline or TOTP service. wrongCode is what a
// wrong TOTP or backup code means to the caller.
func noxError(c *gin.Context, err error, wrongCode *errors.RstError) *errors.RstError {
	var authErr *noxauth.AuthError
	logged := stdErrors.As(err, &authErr) && authErr.Err != nil
	if logged {
		// A failing dependency behind the answer (Redis, decryption): keep it for Sentry.
		_ = c.Error(err)
	}
	switch {
	case stdErrors.Is(err, noxauth.ErrRateLimited):
		setRetryAfter(c, authErr.RetryAfter)
		return ErrUserOtpRateLimited
	case stdErrors.Is(err, noxauth.ErrMFAInvalid):
		return wrongCode
	case stdErrors.Is(err, noxauth.ErrStateInvalid):
		return ErrInvalidState
	case stdErrors.Is(err, noxauth.ErrBanned):
		return ErrUserBanned
	case stdErrors.Is(err, noxauth.ErrNotActivated):
		return ErrUserNotActivated
	case stdErrors.Is(err, noxauth.ErrUnauthorized):
		return ErrInvalidCredentials
	}
	if !logged {
		_ = c.Error(err)
	}
	return ErrServer
}

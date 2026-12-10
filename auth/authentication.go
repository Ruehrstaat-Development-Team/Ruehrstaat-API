package auth

import (
	"context"
	stdErrors "errors"
	"fmt"
	"os"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/util"
	"slices"
	"strings"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	noxauth "github.com/sevenitynet/octanox/auth"
	"github.com/sevenitynet/octanox/auth/totp"
	"gorm.io/gorm"
)

const FreshBrowserSessionMaxAge = 15 * time.Minute
const RefreshReplayRaceGracePeriod = 5 * time.Second

func CheckUserLoginAllowance(user *entities.User) *errors.RstError {
	if !user.IsActivated {
		return ErrUserNotActivated
	}

	if user.IsBanned {
		return ErrUserBanned
	}

	return nil
}

// loginPipeline finishes password and Discord logins: account checks, the TOTP step and the
// session.
// Set by InitializeCredentials.
var loginPipeline *noxauth.Pipeline

// InitializeCredentials sets up password login and TOTP on the shared adapters. It needs the
// session manager, so it runs after InitializeSessions. TOTP_BACKUP_PEPPER (optional, at least
// 32 bytes) binds new backup code hashes to the server.
func InitializeCredentials(secrets *noxauth.SecretBox, rateLimiter noxauth.RateLimiter, replay totp.ReplayGuard, states noxauth.OAuthStateStore, audit noxauth.AuditSink) error {
	pepper := []byte(os.Getenv("TOTP_BACKUP_PEPPER"))
	if len(pepper) == 0 {
		authLog.Println("Warning: TOTP_BACKUP_PEPPER is not set; new backup codes are hashed without a server-side pepper")
	}
	service, err := totp.NewService(totp.Config{
		Issuer:           "Ruehrstaat-Squadron",
		SecretBox:        secrets,
		Store:            totpStore{},
		ReplayGuard:      replay,
		BackupCodePepper: pepper,
		RateLimiter:      rateLimiter,
		RatePolicy:       mfaLimit.policy,
		Audit:            audit,
	})
	if err != nil {
		return fmt.Errorf("totp service: %w", err)
	}
	// MFAPolicy stays octanox's default: a password login of an account with TOTP needs a code.
	pipeline, err := noxauth.NewPipeline(noxauth.PipelineConfig{
		AccountPolicy:  noxauth.AccountPolicyFunc(loginAllowed),
		MFAVerifiers:   map[string]noxauth.MFAVerifier{totpMethod: service},
		StateStore:     states,
		RateLimiter:    rateLimiter,
		MFARatePolicy:  mfaLimit.policy,
		SessionManager: sessions,
		AuditSink:      audit,
	})
	if err != nil {
		return fmt.Errorf("login pipeline: %w", err)
	}
	limiter, totpService, loginPipeline = rateLimiter, service, pipeline
	return nil
}

// loginAllowed is the pipeline's account check, before the TOTP step and again after it.
func loginAllowed(ctx context.Context, subject, _, _ string) error {
	id, err := uuid.Parse(subject)
	if err != nil {
		return noxauth.ErrUnauthorized
	}
	user := &entities.User{}
	if err := db.DB.WithContext(ctx).Where("id = ?", id).First(user).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return noxauth.ErrUnauthorized
		}
		return fmt.Errorf("load login user: %w", err)
	}
	switch CheckUserLoginAllowance(user) {
	case ErrUserNotActivated:
		return noxauth.ErrNotActivated
	case ErrUserBanned:
		return noxauth.ErrBanned
	}
	return nil
}

// Login signs a user in with email and password. For accounts with TOTP it needs otp, or it
// fails with ErrUserOtpMissing and returns the state for CompleteLoginWithOTP.
func Login(c *gin.Context, email string, password string, otp *string) (*TokenPair, *entities.User, string, *errors.RstError) {
	email = NormalizeEmail(email)
	if err := loginIPLimit.reserve(c, clientIPKey(c)); err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventLoginRateLimited, Email: email, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: false, ErrorReason: "rate_limited_ip"})
		return nil, nil, "", err
	}
	if err := loginAccountLimit.reserve(c, email); err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventLoginRateLimited, Email: email, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: false, ErrorReason: "rate_limited"})
		return nil, nil, "", err
	}

	user := &entities.User{}
	if err := FindUniqueUserByEmail(c.Request.Context(), email, user); err != nil {
		if err != ErrUserNotFound && err != ErrEmailAmbiguous {
			return nil, nil, "", err
		}
		// As slow as checking a real account's password, so the answer tells nothing about the email.
		_, _ = verifyPassword(password, "")
		logging.LogLoginFailed(email, c.ClientIP(), c.Request.UserAgent(), "user_not_found")
		return nil, nil, "", ErrInvalidCredentials
	}

	pair, state, err := loginWithPassword(c, user, password, otp)
	if err == nil || err == ErrUserOtpMissing {
		loginAccountLimit.reset(c, email)
	}
	return pair, user, state, err
}

func loginWithPassword(c *gin.Context, user *entities.User, password string, otp *string) (*TokenPair, string, *errors.RstError) {
	ok, upgradeErr := checkPassword(c.Request.Context(), user, password)
	if upgradeErr != nil {
		_ = c.Error(upgradeErr)
	}
	if !ok {
		logging.LogLoginFailed(user.Email, c.ClientIP(), c.Request.UserAgent(), "invalid_password")
		return nil, "", ErrInvalidCredentials
	}

	primary := noxauth.PrimaryResult{
		Subject:     user.ID.String(),
		Method:      "password",
		SessionType: entities.SessionTypeBrowser,
		AMR:         []string{"pwd"},
		ClientIP:    c.ClientIP(),
		UserAgent:   c.Request.UserAgent(),
		RefreshTTL:  browserSessionTTL,
		MFAEnrolled: user.HasTwoFactor(),
		MFAMethods:  []string{totpMethod},
	}
	if otp != nil && len(*otp) >= 6 && len(*otp) <= 8 {
		primary.InlineMFA = &noxauth.MFAFactor{Method: totpMethod, Code: *otp}
	}
	outcome, err := loginPipeline.Complete(c.Request.Context(), primary)
	if err != nil {
		return nil, "", noxError(c, err, ErrUserOtpWrong)
	}
	if outcome.Status == noxauth.StatusMFARequired {
		// Bind the pending login to the password it checked: a change or reset ends it.
		state, rstErr := pendingMFAState(c, user.ID.String(), util.HashToken(user.Password), outcome.Challenge)
		if rstErr != nil {
			return nil, "", rstErr
		}
		return nil, state, ErrUserOtpMissing
	}

	pair, rstErr := tokenPairFrom(outcome.Tokens)
	if rstErr != nil {
		return nil, "", rstErr
	}
	addUserToSentry(user, c)
	return pair, "", nil
}

// pendingMFAState records whom a login waiting for its TOTP code belongs to and returns the state
// it goes on with. passwordHash binds it to the password the login checked; a login without a
// password (Discord) passes "".
func pendingMFAState(c *gin.Context, userID string, passwordHash string, challenge *noxauth.PendingMFAChallenge) (string, *errors.RstError) {
	binding := userID + ":" + passwordHash
	if err := cache.Redis.Set(c.Request.Context(), pendingLoginKeyPrefix+challenge.ChallengeID, binding, time.Until(challenge.ExpiresAt)).Err(); err != nil {
		_ = c.Error(err)
		return "", ErrServer
	}
	return challenge.ChallengeID + "." + challenge.BindingToken, nil
}

// CompleteLoginWithOTP finishes a login that Login answered with ErrUserOtpMissing, or a
// DiscordLogin's MFAState. A wrong code (ErrUserOtpWrong) keeps the state usable until the TOTP
// budget runs out.
func CompleteLoginWithOTP(c *gin.Context, state string, code string) (*TokenPair, *errors.RstError) {
	challengeID, bindingToken, ok := strings.Cut(state, ".")
	if !ok {
		return nil, ErrInvalidState
	}
	if err := checkPendingLoginPassword(c, challengeID); err != nil {
		return nil, err
	}
	outcome, err := loginPipeline.VerifyPendingMFA(c.Request.Context(), noxauth.VerifyPendingMFARequest{
		ChallengeID:  challengeID,
		BindingToken: bindingToken,
		Factor:       noxauth.MFAFactor{Method: totpMethod, Code: code},
		ClientIP:     c.ClientIP(),
		UserAgent:    c.Request.UserAgent(),
	})
	if err != nil {
		return nil, noxError(c, err, ErrUserOtpWrong)
	}
	// A password change that committed between the check above and the new session revoked every
	// session but this one, so check again and drop the new session if the password changed.
	if err := checkPendingLoginPassword(c, challengeID); err != nil {
		if revokeErr := (sessionStore{}).RevokeSession(c.Request.Context(), outcome.Tokens.SessionID); revokeErr != nil {
			_ = c.Error(revokeErr)
			return nil, ErrServer
		}
		return nil, err
	}
	return tokenPairFrom(outcome.Tokens)
}

// pendingLoginKeyPrefix keys "<user id>:<util.HashToken of the password hash>" by the challenge ID
// of a pending TOTP login, for as long as the challenge lives.
const pendingLoginKeyPrefix = "login:pending:"

// checkPendingLoginPassword refuses a pending TOTP login, like an expired one, once the user's
// password hash is no longer the one the login checked. It runs before the code is checked, so
// a refused login uses up no code.
func checkPendingLoginPassword(c *gin.Context, challengeID string) *errors.RstError {
	binding, err := cache.Redis.Get(c.Request.Context(), pendingLoginKeyPrefix+challengeID).Result()
	if stdErrors.Is(err, redis.Nil) {
		return ErrInvalidState
	}
	if err != nil {
		_ = c.Error(err)
		return ErrServer
	}
	userID, passwordHash, _ := strings.Cut(binding, ":")
	user := &entities.User{}
	if err := db.DB.WithContext(c.Request.Context()).Where("id = ?", userID).First(user).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return ErrInvalidState
		}
		_ = c.Error(err)
		return ErrServer
	}
	if passwordHash != "" && util.HashToken(user.Password) != passwordHash {
		return ErrInvalidState
	}
	return nil
}

func loadAuthorizedUser(ctx *gin.Context, userID uuid.UUID) (*entities.User, *errors.RstError) {
	user := &entities.User{}
	if res := db.DB.WithContext(ctx.Request.Context()).Where("id = ?", userID).First(user); res.Error != nil {
		return nil, ErrInvalidToken
	}
	if err := CheckUserLoginAllowance(user); err != nil {
		return nil, err
	}

	addUserToSentry(user, ctx)
	return user, nil
}

// requireSessionTypes returns the request's access-token session if it is of one of the types.
func requireSessionTypes(ctx *gin.Context, types ...string) (*noxauth.Principal, *errors.RstError) {
	p, err := requestPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	if p == nil || !slices.Contains(types, p.SessionType) {
		return nil, ErrUnauthorized
	}
	addUserToSentry(principalSession(p).user, ctx)
	return p, nil
}

// requireBoundBrowserSession authenticates a website request: the access token of a browser
// session, sent together with that same session's refresh cookie.
func requireBoundBrowserSession(ctx *gin.Context) (*noxauth.Principal, *errors.RstError) {
	p, err := requireSessionTypes(ctx, entities.SessionTypeBrowser)
	if err != nil {
		return nil, err
	}
	refreshToken, cookieErr := ctx.Cookie(refreshCookieName)
	if cookieErr != nil {
		return nil, ErrUnauthorized
	}
	cookieSession, current, lookupErr := findSessionByRefreshToken(db.DB.WithContext(ctx.Request.Context()), refreshToken, false)
	if lookupErr != nil {
		_ = ctx.Error(lookupErr)
		return nil, ErrServer
	}
	if cookieSession == nil || !current || cookieSession.ID != principalSession(p).session.ID {
		return nil, ErrUnauthorized
	}
	return p, nil
}

func RequireSessionBoundAuth(ctx *gin.Context) (*entities.User, *errors.RstError) {
	p, err := requireBoundBrowserSession(ctx)
	if err != nil {
		return nil, err
	}
	return principalSession(p).user, nil
}

// RequireCurrentBrowserSession authenticates with the refresh cookie alone, for
// RequireFreshBrowserSession.
func RequireCurrentBrowserSession(ctx *gin.Context) (*entities.User, *entities.RefreshToken, *errors.RstError) {
	refreshToken, cookieErr := ctx.Cookie(refreshCookieName)
	if cookieErr != nil {
		return nil, nil, ErrUnauthorized
	}
	session, current, err := findSessionByRefreshToken(db.DB.WithContext(ctx.Request.Context()), refreshToken, false)
	if err != nil {
		_ = ctx.Error(err)
		return nil, nil, ErrServer
	}
	if session == nil || !current || session.IsRevoked || !session.ExpiresAt.After(time.Now()) || session.SessionType != entities.SessionTypeBrowser {
		return nil, nil, ErrUnauthorized
	}

	user, userErr := loadAuthorizedUser(ctx, session.UserID)
	if userErr != nil {
		return nil, nil, ErrUnauthorized
	}
	return user, session, nil
}

// RequireFreshBrowserSession authenticates a website request for actions that need a sign-in
// within the last FreshBrowserSessionMaxAge. A valid access token must belong to the refresh
// cookie's session; without one the cookie alone authenticates, so a stale sign-in gets
// ErrRecentAuthenticationRequired (the website's re-auth prompt) even after the access token
// expired: the website does not refresh-and-retry auth/* requests.
func RequireFreshBrowserSession(ctx *gin.Context) (*entities.User, *entities.RefreshToken, *errors.RstError) {
	p, err := requestPrincipal(ctx)
	if err != nil {
		return nil, nil, err
	}
	var user *entities.User
	var session *entities.RefreshToken
	if p != nil {
		if p, err = requireBoundBrowserSession(ctx); err != nil {
			return nil, nil, err
		}
		user, session = principalSession(p).user, principalSession(p).session
	} else {
		// Only the cookie vouches for the request, and OriginGuard skips GETs, so a browser
		// must come from the website.
		if err := ValidateSessionEstablishingRequest(ctx.Request); err != nil {
			return nil, nil, err
		}
		if user, session, err = RequireCurrentBrowserSession(ctx); err != nil {
			return nil, nil, err
		}
	}
	if !hasRecentBrowserSessionAuthTime(session.AuthTime, time.Now()) {
		return nil, nil, ErrRecentAuthenticationRequired
	}
	return user, session, nil
}

// Extract returns the user of the request's access token, of any session type; nil without one.
func Extract(ctx *gin.Context) *entities.User {
	p, _ := requestPrincipal(ctx)
	if p == nil {
		return nil
	}
	return principalSession(p).user
}

func hasRecentBrowserSessionAuthTime(authTime time.Time, now time.Time) bool {
	if authTime.IsZero() {
		return false
	}
	return authTime.Add(FreshBrowserSessionMaxAge).After(now)
}

func addUserToSentry(user *entities.User, ctx *gin.Context) {
	hub := sentry.GetHubFromContext(ctx.Request.Context())
	if hub != nil {
		hub.Scope().SetUser(sentry.User{ID: user.ID.String(), Email: user.Email, IPAddress: ctx.ClientIP(), Username: user.CmdrName})
	}
}

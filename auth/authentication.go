package auth

import (
	"context"
	"net"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/services/user_service"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	noxauth "github.com/sevenitynet/octanox/auth"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const failedAttemptCounterTTL = time.Hour
const FreshBrowserSessionMaxAge = 15 * time.Minute
const RefreshReplayRaceGracePeriod = 5 * time.Second

const (
	OTPMaxAttempts                    = 5
	OTPBlockDuration                  = 15 * time.Minute
	OTPKeyPrefix                      = "rate:otp:"
	LoginMaxAttempts                  = 5
	LoginBlockDuration                = 30 * time.Minute
	LoginKeyPrefix                    = "rate:login:"
	PasswordResetRequestMaxAttempts   = 3
	PasswordResetRequestBlockDuration = time.Hour
	PasswordResetRequestKeyPrefix     = "rate:password-reset:request:"
	RegisterMaxAttempts               = 3
	RegisterBlockDuration             = 2 * time.Hour
	RegisterKeyPrefix                 = "rate:register:"
	QuickLoginRequestMaxAttempts      = 10
	QuickLoginRequestBlockDuration    = 15 * time.Minute
	QuickLoginRequestKeyPrefix        = "rate:quicklogin:request:"
	QuickLoginMaxAttempts             = 5
	QuickLoginBlockDuration           = 15 * time.Minute
	QuickLoginKeyPrefix               = "rate:quicklogin:"
	PassiveLoginRequestMaxAttempts    = 10
	PassiveLoginRequestBlockDuration  = 15 * time.Minute
	PassiveLoginRequestKeyPrefix      = "rate:passivelogin:request:"
	PassiveLoginMaxAttempts           = 5
	PassiveLoginBlockDuration         = 15 * time.Minute
	PassiveLoginKeyPrefix             = "rate:passivelogin:"
)

func CheckUserLoginAllowance(user *entities.User) *errors.RstError {
	if !user.IsActivated {
		return ErrUserNotActivated
	}

	if user.IsBanned {
		return ErrUserBanned
	}

	return nil
}

// Tries to login a user with the given email and password.
// Returns a token pair if successful, otherwise an error.
func Login(c *gin.Context, email string, password string, otp *string) (*TokenPair, *entities.User, *errors.RstError) {
	email = NormalizeEmail(email)
	if err := checkLoginRateLimit(c.Request.Context(), email, c.ClientIP()); err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventLoginRateLimited, Email: email, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: false, ErrorReason: "rate_limited"})
		return nil, nil, err
	}

	user := &entities.User{}

	if err := FindUniqueUserByEmail(c.Request.Context(), email, user); err != nil {
		incrementLoginFailedAttempt(c.Request.Context(), email, c.ClientIP())
		if err == ErrEmailAmbiguous {
			logging.LogLoginFailed(email, c.ClientIP(), c.Request.UserAgent(), "ambiguous_email")
			return nil, nil, ErrInvalidCredentials
		}
		logging.LogLoginFailed(email, c.ClientIP(), c.Request.UserAgent(), "user_not_found")
		return nil, nil, ErrUserNotFound
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)); err != nil {
		incrementLoginFailedAttempt(c.Request.Context(), email, c.ClientIP())
		logging.LogLoginFailed(email, c.ClientIP(), c.Request.UserAgent(), "invalid_password")
		return nil, nil, ErrInvalidCredentials
	}

	if currentCost, err := bcrypt.Cost([]byte(user.Password)); err == nil && currentCost < BcryptCost {
		if newHash, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost); err == nil {
			previousHash := user.Password
			user.Password = string(newHash)
			_ = user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
				if lockedUser.Password != previousHash {
					return nil
				}
				lockedUser.Password = user.Password
				return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "Password")
			})
		}
	}

	if err := CheckUserLoginAllowance(user); err != nil {
		return nil, user, err
	}

	if user.HasTwoFactor() {
		if otp == nil || len(*otp) < 6 || len(*otp) > 8 {
			return nil, user, ErrUserOtpMissing
		}

		if err := checkOtpRateLimit(c.Request.Context(), user.ID.String()); err != nil {
			return nil, user, err
		}

		plainSecret := ""
		if user.OtpSecret != nil {
			if dec, err := OtpDecryptString(*user.OtpSecret); err == nil {
				plainSecret = dec
			}
		}

		if plainSecret == "" || !totp.Validate(*otp, plainSecret) {
			if err := TryBackupCodes(c, user, otp); err != nil {
				incrementOtpFailedAttempt(c.Request.Context(), user.ID.String())
				logging.Log2FAFailed(user.ID, email, c.ClientIP(), "invalid_otp")
				return nil, user, err
			}
			logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.Event2FABackupCodeUsed, UserID: &user.ID, Email: email, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: true})
		}

		resetOtpFailedAttempts(c.Request.Context(), user.ID.String())
	}

	tokenPair, err := CreateTokenPairForUser(c, user)
	if err != nil {
		return nil, user, err
	}

	resetLoginFailedAttempts(c.Request.Context(), email, c.ClientIP())
	logging.LogLoginSuccess(user.ID, email, c.ClientIP(), c.Request.UserAgent())
	return tokenPair, user, nil
}

func CompleteLoginWithOTP(c *gin.Context, userID string, passwordHash string, otp string) (*TokenPair, *entities.User, *errors.RstError) {
	parsedUserID, parseErr := uuid.Parse(userID)
	if parseErr != nil {
		return nil, nil, ErrInvalidState
	}

	user := &entities.User{}
	if err := db.DB.WithContext(c.Request.Context()).Where("id = ?", parsedUserID).First(user).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil, ErrUserNotFound
		}
		return nil, nil, errors.NewDBErrorFromError(err)
	}
	if !loginOtpPasswordBindingMatches(user, passwordHash) {
		return nil, user, ErrInvalidState
	}

	if err := CheckUserLoginAllowance(user); err != nil {
		return nil, user, err
	}
	if !user.HasTwoFactor() {
		return nil, user, ErrInvalidCredentials
	}
	if len(otp) < 6 || len(otp) > 8 {
		return nil, user, ErrUserOtpMissing
	}
	if err := checkOtpRateLimit(c.Request.Context(), user.ID.String()); err != nil {
		return nil, user, err
	}

	plainSecret := ""
	if user.OtpSecret != nil {
		if dec, err := OtpDecryptString(*user.OtpSecret); err == nil {
			plainSecret = dec
		}
	}

	if plainSecret == "" || !totp.Validate(otp, plainSecret) {
		if err := TryBackupCodes(c, user, &otp); err != nil {
			incrementOtpFailedAttempt(c.Request.Context(), user.ID.String())
			logging.Log2FAFailed(user.ID, user.Email, c.ClientIP(), "invalid_otp")
			return nil, user, err
		}
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.Event2FABackupCodeUsed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: true})
	}

	resetOtpFailedAttempts(c.Request.Context(), user.ID.String())
	tokenPair, err := CreateTokenPairForUser(c, user)
	if err != nil {
		return nil, user, err
	}

	addUserToSentry(user, c)
	logging.LogLoginSuccess(user.ID, user.Email, c.ClientIP(), c.Request.UserAgent())
	return tokenPair, user, nil
}

func loginOtpPasswordBindingMatches(user *entities.User, passwordHash string) bool {
	return user != nil && passwordHash != "" && user.Password == passwordHash
}

// Tries to use a backup code to do a two factor authentication.

func consumeBackupCodeFromUser(user *entities.User, otp string) bool {
	if user == nil || len(user.OtpBackupCodes) == 0 {
		return false
	}

	removeIndex := -1
	for i, stored := range user.OtpBackupCodes {
		code, err := OtpDecryptString(stored)
		if err != nil {
			continue
		}
		if code == otp {
			removeIndex = i
			break
		}
	}

	if removeIndex == -1 {
		return false
	}

	user.OtpBackupCodes = append(user.OtpBackupCodes[:removeIndex], user.OtpBackupCodes[removeIndex+1:]...)
	return true
}

func ConsumeBackupCodeFromUser(user *entities.User, otp string) bool {
	return consumeBackupCodeFromUser(user, otp)
}

func TryBackupCodes(c *gin.Context, user *entities.User, otp *string) *errors.RstError {
	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if !consumeBackupCodeFromUser(lockedUser, *otp) {
			return ErrUserOtpWrong.Error()
		}
		user.OtpBackupCodes = lockedUser.OtpBackupCodes
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "OtpBackupCodes")
	}); err != nil {
		if err.Error() == ErrUserOtpWrong.String() {
			return ErrUserOtpWrong
		}
		return errors.NewDBErrorFromError(err)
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

// RequireCurrentBrowserSession authenticates with the refresh cookie alone, for browser
// navigations that carry no access token (the Discord link callback).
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

// RequireFreshBrowserSession is RequireSessionBoundAuth for actions that need a sign-in within
// the last FreshBrowserSessionMaxAge.
func RequireFreshBrowserSession(ctx *gin.Context) (*entities.User, *entities.RefreshToken, *errors.RstError) {
	p, err := requireBoundBrowserSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !hasRecentBrowserSessionAuthTime(p.AuthTime, time.Now()) {
		return nil, nil, ErrRecentAuthenticationRequired
	}
	session := principalSession(p)
	return session.user, session.session, nil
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

func rateLimitIdentifierWithClientIP(identifier string, clientIP string) string {
	trimmedIdentifier := strings.TrimSpace(identifier)
	trimmedIP := strings.TrimSpace(clientIP)
	if parsedIP := net.ParseIP(trimmedIP); parsedIP != nil {
		trimmedIP = parsedIP.String()
	}
	if trimmedIP == "" {
		trimmedIP = "unknown"
	}
	return trimmedIdentifier + "|ip:" + trimmedIP
}

func addUserToSentry(user *entities.User, ctx *gin.Context) {
	hub := sentry.GetHubFromContext(ctx.Request.Context())
	if hub != nil {
		hub.Scope().SetUser(sentry.User{ID: user.ID.String(), Email: user.Email, IPAddress: ctx.ClientIP(), Username: user.CmdrName})
	}
}

func checkOtpRateLimit(c context.Context, userID string) *errors.RstError {
	return checkRateLimit(c, OTPKeyPrefix, userID, OTPMaxAttempts, OTPBlockDuration, ErrUserOtpRateLimited)
}

func CheckOtpRateLimit(c context.Context, userID string) *errors.RstError {
	return checkOtpRateLimit(c, userID)
}

func incrementOtpFailedAttempt(c context.Context, userID string) {
	incrementFailedAttempt(c, OTPKeyPrefix, userID, OTPMaxAttempts, OTPBlockDuration)
}

func IncrementOtpFailedAttempt(c context.Context, userID string) {
	incrementOtpFailedAttempt(c, userID)
}

func resetOtpFailedAttempts(c context.Context, userID string) {
	resetFailedAttempts(c, OTPKeyPrefix, userID)
}

func ResetOtpFailedAttempts(c context.Context, userID string) {
	resetOtpFailedAttempts(c, userID)
}

func checkLoginRateLimit(c context.Context, email string, clientIP string) *errors.RstError {
	return checkRateLimit(c, LoginKeyPrefix, rateLimitIdentifierWithClientIP(email, clientIP), LoginMaxAttempts, LoginBlockDuration, ErrLoginRateLimited)
}

func incrementLoginFailedAttempt(c context.Context, email string, clientIP string) {
	incrementFailedAttempt(c, LoginKeyPrefix, rateLimitIdentifierWithClientIP(email, clientIP), LoginMaxAttempts, LoginBlockDuration)
}

func resetLoginFailedAttempts(c context.Context, email string, clientIP string) {
	resetFailedAttempts(c, LoginKeyPrefix, rateLimitIdentifierWithClientIP(email, clientIP))
}

func CheckAndIncrementPasswordResetRequestRateLimit(c context.Context, email string, clientIP string) *errors.RstError {
	email = NormalizeEmail(email)
	if err := checkPasswordResetRequestRateLimit(c, email, clientIP); err != nil {
		return err
	}
	incrementPasswordResetRequestAttempt(c, email, clientIP)
	return nil
}

func checkPasswordResetRequestRateLimit(c context.Context, email string, clientIP string) *errors.RstError {
	return checkRateLimit(c, PasswordResetRequestKeyPrefix, rateLimitIdentifierWithClientIP(email, clientIP), PasswordResetRequestMaxAttempts, PasswordResetRequestBlockDuration, ErrPasswordResetRateLimited)
}

func incrementPasswordResetRequestAttempt(c context.Context, email string, clientIP string) {
	incrementFailedAttempt(c, PasswordResetRequestKeyPrefix, rateLimitIdentifierWithClientIP(email, clientIP), PasswordResetRequestMaxAttempts, PasswordResetRequestBlockDuration)
}

func checkRegistrationRateLimit(c context.Context, email string) *errors.RstError {
	return checkRateLimit(c, RegisterKeyPrefix, email, RegisterMaxAttempts, RegisterBlockDuration, ErrRegistrationRateLimited)
}

func checkQuickLoginRateLimit(c context.Context, userID string) *errors.RstError {
	return checkRateLimit(c, QuickLoginKeyPrefix, userID, QuickLoginMaxAttempts, QuickLoginBlockDuration, ErrQuickloginRateLimited)
}

func checkQuickLoginRequestRateLimit(c context.Context, clientIP string) *errors.RstError {
	return checkRateLimit(c, QuickLoginRequestKeyPrefix, clientIP, QuickLoginRequestMaxAttempts, QuickLoginRequestBlockDuration, ErrQuickloginRequestRateLimited)
}

func checkPassiveLoginRequestRateLimit(c context.Context, clientIP string) *errors.RstError {
	return checkRateLimit(c, PassiveLoginRequestKeyPrefix, clientIP, PassiveLoginRequestMaxAttempts, PassiveLoginRequestBlockDuration, ErrPassiveLoginRequestRateLimited)
}

func checkPassiveLoginRateLimit(c context.Context, userID string) *errors.RstError {
	return checkRateLimit(c, PassiveLoginKeyPrefix, userID, PassiveLoginMaxAttempts, PassiveLoginBlockDuration, ErrPassiveLoginRateLimited)
}

func incrementRegistrationFailedAttempt(c context.Context, email string) {
	incrementFailedAttempt(c, RegisterKeyPrefix, email, RegisterMaxAttempts, RegisterBlockDuration)
}

func incrementQuickLoginFailedAttempt(c context.Context, userID string) {
	incrementFailedAttempt(c, QuickLoginKeyPrefix, userID, QuickLoginMaxAttempts, QuickLoginBlockDuration)
}

func incrementQuickLoginRequestAttempt(c context.Context, clientIP string) {
	incrementFailedAttempt(c, QuickLoginRequestKeyPrefix, clientIP, QuickLoginRequestMaxAttempts, QuickLoginRequestBlockDuration)
}

func incrementPassiveLoginRequestAttempt(c context.Context, clientIP string) {
	incrementFailedAttempt(c, PassiveLoginRequestKeyPrefix, clientIP, PassiveLoginRequestMaxAttempts, PassiveLoginRequestBlockDuration)
}

func incrementPassiveLoginFailedAttempt(c context.Context, userID string) {
	incrementFailedAttempt(c, PassiveLoginKeyPrefix, userID, PassiveLoginMaxAttempts, PassiveLoginBlockDuration)
}

func resetRegistrationFailedAttempts(c context.Context, email string) {
	resetFailedAttempts(c, RegisterKeyPrefix, email)
}

func resetQuickLoginFailedAttempts(c context.Context, userID string) {
	resetFailedAttempts(c, QuickLoginKeyPrefix, userID)
}

func resetPassiveLoginFailedAttempts(c context.Context, userID string) {
	resetFailedAttempts(c, PassiveLoginKeyPrefix, userID)
}

func checkRateLimit(c context.Context, keyPrefix string, identifier string, maxAttempts int, blockDuration time.Duration, rateLimitError *errors.RstError) *errors.RstError {
	if cache.Redis == nil {
		return nil
	}

	key := keyPrefix + identifier
	blocked, err := cache.Redis.Get(c, key+":blocked").Result()
	if err == nil && blocked == "1" {
		return rateLimitError
	}

	attempts, err := cache.Redis.Get(c, key).Result()
	if err == nil {
		count, _ := strconv.Atoi(attempts)
		if count >= maxAttempts {
			return rateLimitError
		}
	}

	return nil
}

func incrementFailedAttempt(c context.Context, keyPrefix string, identifier string, maxAttempts int, blockDuration time.Duration) {
	if cache.Redis == nil {
		return
	}

	key := keyPrefix + identifier
	count, err := cache.Redis.Incr(c, key).Result()
	if err != nil {
		return
	}
	if count == 1 {
		_ = cache.Redis.Expire(c, key, failedAttemptCounterTTL).Err()
	}
	if count >= int64(maxAttempts) {
		_ = cache.Redis.Set(c, key+":blocked", "1", blockDuration).Err()
	}
}

func resetFailedAttempts(c context.Context, keyPrefix string, identifier string) {
	if cache.Redis == nil {
		return
	}

	key := keyPrefix + identifier
	_ = cache.Redis.Del(c, key, key+":blocked").Err()
}

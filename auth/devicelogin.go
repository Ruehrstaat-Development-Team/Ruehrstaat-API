package auth

import (
	stdErrors "errors"
	"fmt"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
	noxauth "github.com/sevenitynet/octanox/auth"
	"github.com/sevenitynet/octanox/auth/device"
)

// Quick login and passive login (desktop linking) are octanox device pulls. The new client gets
// a user code ("token", octanox's default XXXX-XXXX) and a secret device code ("sessionId"). A
// browser session signed in within FreshBrowserSessionMaxAge approves the user code, once, and
// the client's next poll with the device code receives a session whose sign-in time is the
// approver's. Pending and approved codes expire together, deviceLoginTTL after the start.

const (
	deviceLoginTTL = 5 * time.Minute
	// The desktop app polls every two seconds; octanox allows twice the polls of one code's life
	// per code and per IP.
	deviceLoginPollInterval = 2 * time.Second
	// deviceNameMeta carries a desktop app's device name from the start to its session.
	deviceNameMeta = "deviceName"
	// quickLoginBinding keeps a quick login's device code out of the passive login poll.
	quickLoginBinding = "quicklogin"
)

// deviceLogins runs quick and passive login. Set by InitializeDeviceLogins.
var deviceLogins *device.Service

var (
	quickLoginStartLimit   = rateLimit{"quicklogin:start:ip", noxauth.RatePolicy{Limit: 10, Window: 15 * time.Minute, BlockDuration: 15 * time.Minute}, ErrQuickloginRequestRateLimited}
	passiveLoginStartLimit = rateLimit{"passivelogin:start:ip", noxauth.RatePolicy{Limit: 10, Window: 15 * time.Minute, BlockDuration: 15 * time.Minute}, ErrPassiveLoginRequestRateLimited}
	// deviceApprovePolicy is octanox's budget for approving user codes, per account and per IP.
	deviceApprovePolicy = noxauth.RatePolicy{Limit: 5, Window: 15 * time.Minute, BlockDuration: 15 * time.Minute, FailClosed: true}
)

// InitializeDeviceLogins sets up quick and passive login. It finishes logins through the login
// pipeline, so it runs after InitializeCredentials.
func InitializeDeviceLogins(states noxauth.OAuthStateStore, audit noxauth.AuditSink) error {
	if loginPipeline == nil {
		return stdErrors.New("device logins need the login pipeline")
	}
	service, err := device.NewService(device.Config{
		StateStore:   states,
		RateLimiter:  limiter,
		RatePolicy:   deviceApprovePolicy,
		Pipeline:     loginPipeline,
		Audit:        audit,
		PullTTL:      deviceLoginTTL,
		PollInterval: deviceLoginPollInterval,
	})
	if err != nil {
		return fmt.Errorf("device login service: %w", err)
	}
	deviceLogins = service
	return nil
}

// passiveLoginBinding ties a passive login's poll to the kind of client that started it, so a
// browser never collects a desktop app's session.
func passiveLoginBinding(c *gin.Context) string {
	if IsNonBrowserRequest(c.Request) {
		return "passivelogin:app"
	}
	return "passivelogin:browser"
}

// StartQuickLogin starts a website sign-in for another device. It returns the user code to show
// and the device code to poll with.
func StartQuickLogin(c *gin.Context) (string, string, *errors.RstError) {
	if err := quickLoginStartLimit.reserve(c, clientIPKey(c)); err != nil {
		return "", "", err
	}
	start, err := deviceLogins.StartPull(c.Request.Context(), entities.SessionTypeBrowser, quickLoginBinding)
	if err != nil {
		_ = c.Error(err)
		return "", "", ErrQuickloginTokenRequestFailed
	}
	return start.UserCode, start.DeviceCode, nil
}

// StartPassiveLogin starts a passive login: a website session, or for desktop a desktop app
// session named deviceName. Only a non-browser client may ask for a desktop session.
func StartPassiveLogin(c *gin.Context, desktop bool, deviceName string) (string, string, *errors.RstError) {
	target, meta := entities.SessionTypeBrowser, map[string]any(nil)
	if desktop {
		if !IsNonBrowserRequest(c.Request) {
			return "", "", ErrDesktopRequestFromBrowser
		}
		target, meta = entities.SessionTypeDesktop, map[string]any{deviceNameMeta: NormalizeDesktopDeviceName(deviceName)}
	}
	if err := passiveLoginStartLimit.reserve(c, clientIPKey(c)); err != nil {
		return "", "", err
	}
	start, err := deviceLogins.StartPullWithMeta(c.Request.Context(), target, passiveLoginBinding(c), meta)
	if err != nil {
		_ = c.Error(err)
		return "", "", ErrPassiveLoginTokenRequestFailed
	}
	return start.UserCode, start.DeviceCode, nil
}

// ApproveQuickLogin approves a quick login's user code for the user of a fresh browser session.
func ApproveQuickLogin(c *gin.Context, userCode string, user *entities.User, session *entities.RefreshToken) *errors.RstError {
	return approveDeviceLogin(c, userCode, user, session, ErrQuickloginRateLimited, ErrQuickloginTokenValidationFailed)
}

// ApprovePassiveLogin approves a passive login's user code for the user of a fresh browser session.
func ApprovePassiveLogin(c *gin.Context, userCode string, user *entities.User, session *entities.RefreshToken) *errors.RstError {
	return approveDeviceLogin(c, userCode, user, session, ErrPassiveLoginRateLimited, ErrPassiveLoginTokenValidationFailed)
}

func approveDeviceLogin(c *gin.Context, userCode string, user *entities.User, session *entities.RefreshToken, limited, failed *errors.RstError) *errors.RstError {
	// Built from the session row, which RequireFreshBrowserSession checked; roles are left out
	// because every request reads them from the database.
	approver := &noxauth.Principal{
		Subject:     user.ID.String(),
		SessionID:   session.ID.String(),
		SessionType: session.SessionType,
		AuthTime:    session.AuthTime,
		AMR:         session.AMR,
	}
	err := deviceLogins.ApprovePull(c.Request.Context(), userCode, approver, FreshBrowserSessionMaxAge, c.ClientIP())
	var authErr *noxauth.AuthError
	switch {
	case err == nil:
		return nil
	case stdErrors.Is(err, noxauth.ErrSessionNotFresh):
		return ErrRecentAuthenticationRequired
	case stdErrors.Is(err, noxauth.ErrRateLimited) && stdErrors.As(err, &authErr):
		setRetryAfter(c, authErr.RetryAfter)
		return limited
	case stdErrors.Is(err, noxauth.ErrStateInvalid):
		return ErrInvalidDeviceCode
	}
	_ = c.Error(err)
	return failed
}

// PollQuickLogin returns the website session of an approved quick login. Before the approval it
// fails like an invalid code.
func PollQuickLogin(c *gin.Context, deviceCode string) (*TokenPair, *errors.RstError) {
	issued, err := pollDeviceLogin(c, deviceCode, quickLoginBinding, ErrQuickloginRateLimited, ErrQuickloginCompletionFailed)
	if err != nil {
		return nil, err
	}
	if issued == nil {
		return nil, ErrQuickloginCompletionFailed
	}
	return tokenPairFrom(issued)
}

// PollPassiveLogin returns the session of an approved passive login and whether it is a desktop
// session. Before the approval it fails with ErrPassiveLoginTokenNotYetVerified, which the
// desktop app waits on.
func PollPassiveLogin(c *gin.Context, deviceCode string) (*TokenPair, bool, *errors.RstError) {
	issued, err := pollDeviceLogin(c, deviceCode, passiveLoginBinding(c), ErrPassiveLoginRateLimited, ErrPassiveLoginCompletionFailed)
	if err != nil {
		return nil, false, err
	}
	if issued == nil {
		return nil, false, ErrPassiveLoginTokenNotYetVerified
	}
	pair, err := tokenPairFrom(issued)
	return pair, issued.SessionType == entities.SessionTypeDesktop, err
}

// pollDeviceLogin returns nil without an error while the login waits for approval.
func pollDeviceLogin(c *gin.Context, deviceCode, binding string, limited, failed *errors.RstError) (*noxauth.TokenPair, *errors.RstError) {
	result, err := deviceLogins.PollPull(c.Request.Context(), deviceCode, binding, c.ClientIP())
	var authErr *noxauth.AuthError
	switch {
	case err == nil:
	case stdErrors.Is(err, noxauth.ErrRateLimited) && stdErrors.As(err, &authErr):
		setRetryAfter(c, authErr.RetryAfter)
		return nil, limited
	case stdErrors.Is(err, noxauth.ErrBanned):
		return nil, ErrUserBanned
	case stdErrors.Is(err, noxauth.ErrNotActivated):
		return nil, ErrUserNotActivated
	case stdErrors.Is(err, noxauth.ErrStateInvalid), stdErrors.Is(err, noxauth.ErrUnauthorized):
		return nil, failed
	default:
		_ = c.Error(err)
		return nil, failed
	}
	if result.Status == device.PollPending {
		return nil, nil
	}
	// Device logins never need a TOTP step (octanox's MFA policy), so an approval issues a session.
	return result.Outcome.Tokens, nil
}

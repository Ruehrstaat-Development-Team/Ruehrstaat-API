package nox

import (
	goerrors "errors"
	"math"
	"net/http"
	"strconv"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
	noxauth "github.com/sevenitynet/octanox/auth"
)

var _ noxauth.ErrorWriter = WriteError

// The Ruehrstaat errors the frontend already knows for octanox's error codes.
var rstErrors = map[string]*errors.RstError{
	noxauth.ErrUnauthorized.Code:          auth.ErrUnauthorized,
	noxauth.ErrForbidden.Code:             auth.ErrForbidden,
	noxauth.ErrBanned.Code:                auth.ErrUserBanned,
	noxauth.ErrNotActivated.Code:          auth.ErrUserNotActivated,
	noxauth.ErrInvalidCredentials.Code:    auth.ErrInvalidCredentials,
	noxauth.ErrWeakPassword.Code:          auth.ErrPasswordTooWeak,
	noxauth.ErrMFAInvalid.Code:            auth.ErrUserOtpWrong,
	noxauth.ErrSessionNotFresh.Code:       auth.ErrRecentAuthenticationRequired,
	noxauth.ErrRefreshReused.Code:         auth.ErrInvalidToken,
	noxauth.ErrStateInvalid.Code:          auth.ErrInvalidState,
	noxauth.ErrRedirectInvalid.Code:       auth.ErrInvalidRedirectUrl,
	noxauth.ErrProviderAlreadyLinked.Code: auth.ErrDiscordAlreadyLinked,
	noxauth.ErrCredentialCloned.Code:      auth.ErrPasskeyCloned,
	// The frontend recognises this rate-limit code; octanox limits login and MFA attempts.
	noxauth.ErrRateLimited.Code: auth.ErrLoginRateLimited,
}

// WriteError answers with Ruehrstaat's {error, code, name} body instead of octanox's default.
func WriteError(c *gin.Context, err error) {
	var authErr *noxauth.AuthError
	if !goerrors.As(err, &authErr) || authErr == nil {
		_ = c.Error(err)
		errors.MiddlewareAbortWithError(c, auth.ErrServer)
		return
	}
	if authErr.Err != nil {
		_ = c.Error(err)
	}
	if authErr.RetryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(max(int(math.Ceil(authErr.RetryAfter.Seconds())), 1)))
	}

	rstErr, ok := rstErrors[authErr.Code]
	if !ok {
		status := authErr.Status
		if status == 0 {
			status = http.StatusInternalServerError
		}
		message := authErr.Message
		if message == "" {
			message = http.StatusText(status)
		}
		rstErr = errors.New(9999, *auth.ErrPackageAuth, status, "", message)
	}
	errors.MiddlewareAbortWithError(c, rstErr)
}

package auth

import (
	"net/http"
	"net/url"
	"os"
	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/services/locale"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
)

const discordLoginCallbackFallbackPath = "auth/callbacks/discord"

// discordMFACookieName carries a Discord login's pending TOTP step to POST /v1/auth/login/totp,
// so the step's state never shows up in a URL or to scripts.
const discordMFACookieName = "discord_mfa"

func setRefreshTokenCookie(c *gin.Context, value string, maxAge int) {
	c.SetSameSite(auth.RefreshCookieSameSiteMode(c.Request))
	c.SetCookie("refresh_token", value, maxAge, "/", "", auth.RequestUsesSecureTransport(c.Request), true)
}

func clearRefreshTokenCookie(c *gin.Context) {
	setRefreshTokenCookie(c, "", -1)
}

func writeSessionTokenResponse(c *gin.Context, token *auth.TokenPair) {
	setRefreshTokenCookie(c, token.RefreshToken, 60*60*24*30)
	c.JSON(http.StatusOK, token)
}

// setDiscordMFACookie lasts as long as the login pipeline's pending challenge (5 minutes).
func setDiscordMFACookie(c *gin.Context, value string, maxAge int) {
	c.SetSameSite(auth.RefreshCookieSameSiteMode(c.Request))
	c.SetCookie(discordMFACookieName, value, maxAge, "/v1/auth/login/totp", "", auth.RequestUsesSecureTransport(c.Request), true)
}

func isBrowserNavigationRequest(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet {
		return false
	}
	if strings.EqualFold(c.GetHeader("Sec-Fetch-Mode"), "navigate") {
		return true
	}
	accept := strings.ToLower(c.GetHeader("Accept"))
	return strings.Contains(accept, "text/html")
}

func discordLoginCallbackFallbackPathForRequest(c *gin.Context) string {
	referer := strings.TrimSpace(c.GetHeader("Referer"))
	if referer == "" {
		return discordLoginCallbackFallbackPath
	}

	normalizedReferer, err := auth.NormalizeFrontendRedirectTarget(referer, false)
	if err != nil {
		return discordLoginCallbackFallbackPath
	}

	frontendBase, err := auth.NormalizeFrontendRedirectTarget("", true)
	if err != nil {
		return discordLoginCallbackFallbackPath
	}

	refererURL, parseErr := url.Parse(normalizedReferer)
	if parseErr != nil {
		return discordLoginCallbackFallbackPath
	}
	frontendBaseURL, parseErr := url.Parse(frontendBase)
	if parseErr != nil {
		return discordLoginCallbackFallbackPath
	}

	basePath := strings.TrimSuffix(frontendBaseURL.Path, "/")
	relativePath := strings.TrimPrefix(refererURL.Path, basePath)
	relativePath = strings.Trim(relativePath, "/")
	if relativePath == "" {
		return discordLoginCallbackFallbackPath
	}

	localeHint := strings.Split(relativePath, "/")[0]
	if !locale.DoesLocaleExist(localeHint) {
		return discordLoginCallbackFallbackPath
	}

	return localeHint + "/" + discordLoginCallbackFallbackPath
}

func redirectDiscordLoginCallbackFailure(c *gin.Context) bool {
	target, err := auth.ResolveFrontendPath(discordLoginCallbackFallbackPathForRequest(c))
	if err != nil {
		return false
	}
	c.Redirect(http.StatusTemporaryRedirect, auth.AppendRedirectQuery(target, map[string]string{"success": "false"}))
	return true
}

// handleDiscordLoginCallbackFailure answers a callback that is not one of this browser's logins,
// so there is no redirect target of its own.
func handleDiscordLoginCallbackFailure(c *gin.Context, rstErr *errors.RstError) {
	if isBrowserNavigationRequest(c) && redirectDiscordLoginCallbackFailure(c) {
		return
	}
	errors.ReturnWithError(c, rstErr)
}

func RegisterRoutes(api *gin.RouterGroup) {
	authApi := api.Group("/auth")

	authApi.POST("/register", register)
	authApi.POST("/login", login)
	authApi.POST("/login/totp", loginTotp)
	authApi.POST("/login/fido2/begin", beginLoginFido2)
	authApi.POST("/login/fido2/end", endLoginFido2)
	authApi.GET("/login/discord", beginDiscordLogin)
	authApi.GET("/discord/callback", discordLoginCallback)
	authApi.POST("/refresh", refreshToken)
	authApi.POST("/logout", logout)
	authApi.POST("/logout/all", logoutAll)

	authApi.GET("/quicklogin", requestQuickLoginToken)
	authApi.PUT("/quicklogin", verifyQuickLoginToken)
	authApi.POST("/quicklogin", completeQuickLogin)

	authApi.GET("/passivelogin", requestPassiveLoginToken)
	authApi.PUT("/passivelogin", verifyPassiveLoginToken)
	authApi.POST("/passivelogin", completePassiveLogin)

	// Used by the desktop app itself (bearer and body tokens, no browser).
	authApi.POST("/desktop/refresh", refreshDesktopSession)
	authApi.POST("/desktop/logout", logoutDesktopSession)
	authApi.GET("/desktop/me", getDesktopUser)

	// Used by the website to list and sign out linked desktop apps.
	authApi.GET("/devices", listDesktopDevices)
	authApi.DELETE("/devices/:id", revokeDesktopDevice)
}

func register(c *gin.Context) {
	if os.Getenv("REGISTRATION_DISABLED") == "true" {
		errors.ReturnWithError(c, auth.ErrRegistrationDisabled)
		return
	}

	dto := &registerBody{}
	if err := c.ShouldBindJSON(dto); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	if err := auth.ReserveRegistrationAttempt(c); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	err := auth.Register(c, dto.Email, dto.Password, dto.CmdrName, false)
	if err == auth.ErrInvalidEmail || err == auth.ErrEmailTaken || err == auth.ErrPasswordTooWeak || err == auth.ErrCmdrNameRequired {
		errors.ReturnWithError(c, err)
		return
	}

	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	c.JSON(200, gin.H{"message": "User created successfully"})
}

func login(c *gin.Context) {
	if err := auth.ValidateSessionEstablishingRequest(c.Request); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	dto := &loginBody{}
	if err := c.ShouldBindJSON(dto); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	token, user, otpState, err := auth.Login(c, dto.Email, dto.Password, dto.Otp)
	if err == auth.ErrInvalidCredentials {
		c.Error(err.Error())
		errors.ReturnWithError(c, auth.ErrUserNotFoundOrInvalidCredentials)
		return
	}

	if err == auth.ErrUserNotActivated {
		c.Error(err.Error())
		activateState := cache.BeginState("resend_activate", user.ID, time.Minute*5)

		c.JSON(err.HtmlCode(), gin.H{
			"error": err.Message(),
			"code":  err.Code(),
			"name":  err.Nickname(),
			"state": activateState,
		})
		return
	}

	if err == auth.ErrUserOtpMissing {
		c.Error(err.Error())
		writeOtpStateError(c, err, otpState)
		return
	}

	if err == auth.ErrUserBanned || err == auth.ErrLoginRateLimited || err == auth.ErrUserOtpRateLimited || err == auth.ErrUserOtpWrong {
		errors.ReturnWithError(c, err)
		return
	}

	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	writeSessionTokenResponse(c, token)
}

func loginTotp(c *gin.Context) {
	if err := auth.ValidateSessionEstablishingRequest(c.Request); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	dto := &loginTotpBody{}
	if err := c.ShouldBindJSON(dto); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	// A Discord login's step comes in its cookie instead, which is never echoed back.
	state, fromCookie := dto.State, false
	if state == "" {
		state, _ = c.Cookie(discordMFACookieName)
		fromCookie = true
	}
	if state == "" {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	token, err := auth.CompleteLoginWithOTP(c, state, dto.Code)
	if err == auth.ErrUserOtpWrong {
		// The login waits for the next code under the same state.
		writeOtpStateError(c, err, dto.State)
		return
	}
	if fromCookie {
		setDiscordMFACookie(c, "", -1)
	}

	if err == auth.ErrInvalidCredentials {
		errors.ReturnWithError(c, auth.ErrUserNotFoundOrInvalidCredentials)
		return
	}

	if err == auth.ErrInvalidState || err == auth.ErrUserBanned || err == auth.ErrUserNotActivated || err == auth.ErrUserOtpRateLimited {
		errors.ReturnWithError(c, err)
		return
	}

	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	writeSessionTokenResponse(c, token)
}

// writeOtpStateError answers with the state to send the TOTP code with.
func writeOtpStateError(c *gin.Context, err *errors.RstError, state string) {
	c.JSON(err.HtmlCode(), gin.H{
		"error": err.Message(),
		"code":  err.Code(),
		"name":  err.Nickname(),
		"state": state,
	})
}

func refreshToken(c *gin.Context) {
	refreshToken, cerr := c.Cookie("refresh_token")
	if cerr != nil {
		c.Error(cerr)
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}

	token, err := auth.Refresh(c, refreshToken)
	if err == auth.ErrUsedRefreshToken {
		c.Error(err.Error())
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}
	if err == auth.ErrUserBanned {
		c.Error(err.Error())
		errors.ReturnWithError(c, err)
		return
	}

	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	writeSessionTokenResponse(c, token)
}

func logout(c *gin.Context) {
	refreshToken, cerr := c.Cookie("refresh_token")
	if cerr != nil {
		c.Error(cerr)
		clearRefreshTokenCookie(c)
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}

	err := auth.Logout(c, refreshToken, false)
	if err == auth.ErrUsedRefreshToken {
		clearRefreshTokenCookie(c)
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	clearRefreshTokenCookie(c)
	c.JSON(200, gin.H{"message": "User logged out successfully"})
}

func logoutAll(c *gin.Context) {
	refreshToken, cerr := c.Cookie("refresh_token")
	if cerr != nil {
		c.Error(cerr)
		clearRefreshTokenCookie(c)
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}

	err := auth.Logout(c, refreshToken, true)
	if err == auth.ErrUsedRefreshToken {
		clearRefreshTokenCookie(c)
		errors.ReturnWithError(c, auth.ErrInvalidToken)
		return
	}
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	clearRefreshTokenCookie(c)
	c.JSON(200, gin.H{"message": "User logged out successfully"})
}

func beginDiscordLogin(c *gin.Context) {
	redirectTo, redirectErr := auth.NormalizeFrontendRedirectTarget(c.Query("redirect_to"), false)
	if redirectErr != nil {
		errors.ReturnWithError(c, redirectErr)
		return
	}

	url, err := auth.BeginDiscordLogin(c, redirectTo)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	c.JSON(200, gin.H{"url": url})
}

// discordLoginCallback sends the browser back to the login's redirect target with success=true
// and a session, success=mfa and the discord_mfa cookie for POST /auth/login/totp (accounts with
// TOTP), or success=false.
func discordLoginCallback(c *gin.Context) {
	if c.Query("state") == "" {
		handleDiscordLoginCallbackFailure(c, auth.ErrStateIsMissing)
		return
	}

	result, err := auth.CompleteDiscordLogin(c)
	if result == nil {
		handleDiscordLoginCallbackFailure(c, err)
		return
	}

	success := "false"
	if err == nil && result.MFAState != "" {
		setDiscordMFACookie(c, result.MFAState, int((5 * time.Minute).Seconds()))
		success = "mfa"
	} else if err == nil {
		setRefreshTokenCookie(c, result.Tokens.RefreshToken, 60*60*24*30)
		success = "true"
	}
	c.Redirect(http.StatusTemporaryRedirect, auth.AppendRedirectQuery(result.RedirectTo, map[string]string{"success": success}))
}

func beginLoginFido2(c *gin.Context) {
	state, options, err := auth.BeginFido2Login()
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	c.JSON(200, gin.H{"state": state, "options": options})
}

func endLoginFido2(c *gin.Context) {
	if err := auth.ValidateSessionEstablishingRequest(c.Request); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	state := c.Query("state")
	if state == "" {
		errors.ReturnWithError(c, auth.ErrStateIsMissing)
		return
	}

	pcc, perr := protocol.ParseCredentialRequestResponseBody(c.Request.Body)
	if perr != nil {
		c.Error(perr)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	user, err := auth.FinishFido2Login(c, state, pcc)
	if err != nil {
		if err == auth.ErrInvalidCredentials || err == auth.ErrUserNotFound {
			c.Error(err.Error())
			errors.ReturnWithError(c, auth.ErrUserNotFoundOrInvalidCredentials)
			return
		}

		if err == auth.ErrInvalidState || err == auth.ErrInvalidSession || err == auth.ErrInvalidUserHandle || err == auth.ErrInvalidFido2Ceremony {
			errors.ReturnWithError(c, err)
			return
		}

		c.Error(err.Error())
		panic(err)
	}

	if err := auth.CheckUserLoginAllowance(user); err != nil {
		if err == auth.ErrUserBanned {
			errors.ReturnWithError(c, err)
			return
		}

		if err == auth.ErrUserNotActivated {
			c.Error(err.Error())
			activateState := cache.BeginState("resend_activate", user.ID, time.Minute*5)

			c.JSON(err.HtmlCode(), gin.H{
				"error": err.Message(),
				"code":  err.Code(),
				"name":  err.Nickname(),
				"state": activateState,
			})
			return
		}

		c.Error(err.Error())
		panic(err)
	}

	token, err := auth.CreateTokenPairForUser(c, user)
	if err != nil {
		c.Error(err.Error())
		panic(err)
	}

	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventFido2LoginSuccess, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true})
	setRefreshTokenCookie(c, token.RefreshToken, 60*60*24*30)
	c.JSON(200, token)
}

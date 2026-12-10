package auth

import (
	stdErrors "errors"
	"fmt"
	"os"
	"strings"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	noxauth "github.com/sevenitynet/octanox/auth"
	"github.com/sevenitynet/octanox/auth/social"
	"gorm.io/gorm"
)

// Login and linking are two providers because Discord sends each back to its own callback.
const (
	discordLoginProvider = "discord_login"
	discordLinkProvider  = "discord_link"
)

// discordOAuth runs Discord's OAuth flows. Set by InitializeDiscord.
var discordOAuth *social.Service

// InitializeDiscord sets up Discord login and linking for DISCORD_CLIENT_ID and
// DISCORD_CLIENT_SECRET, with the callbacks under BACKEND_URL. The flows' state lives in states.
func InitializeDiscord(states noxauth.OAuthStateStore) error {
	backendURL := os.Getenv("BACKEND_URL")
	allowedOrigin := ""
	if base, err := frontendRedirectBase(); err == nil {
		allowedOrigin = base.Scheme + "://" + base.Host
	}
	service, err := social.NewService(social.Config{
		StateStore:    states,
		AllowedOrigin: allowedOrigin,
		CookieSecure:  strings.HasPrefix(strings.ToLower(backendURL), "https://"),
	})
	if err != nil {
		return fmt.Errorf("discord: %w", err)
	}
	for name, callbackPath := range map[string]string{
		discordLoginProvider: "/v1/auth/discord/callback",
		discordLinkProvider:  "/v1/users/link/discord/callback",
	} {
		provider := social.DiscordPreset(os.Getenv("DISCORD_CLIENT_ID"), os.Getenv("DISCORD_CLIENT_SECRET"), backendURL+callbackPath)
		provider.Name = name
		if err := service.RegisterProvider(provider); err != nil {
			return fmt.Errorf("discord %s: %w", name, err)
		}
	}
	discordOAuth = service
	return nil
}

// BeginDiscordLogin returns Discord's authorize URL for a login that comes back to redirectTo, a
// URL from NormalizeFrontendRedirectTarget.
func BeginDiscordLogin(c *gin.Context, redirectTo string) (string, *errors.RstError) {
	url, err := discordOAuth.BeginLogin(c.Request.Context(), c, discordLoginProvider, redirectTo)
	if err != nil {
		return "", discordError(c, err)
	}
	return url, nil
}

// DiscordLogin is how a Discord login came back.
type DiscordLogin struct {
	RedirectTo string     // the URL the login began with
	Tokens     *TokenPair // the session, for accounts without TOTP
	MFAState   string     // for accounts with TOTP instead: the state for CompleteLoginWithOTP
}

// CompleteDiscordLogin finishes the login Discord sent the browser back from. It returns nil if
// the callback is not one of this browser's logins or Discord does not confirm the account;
// otherwise RedirectTo is set, also when the login fails.
func CompleteDiscordLogin(c *gin.Context) (*DiscordLogin, *errors.RstError) {
	ctx := c.Request.Context()
	result, err := discordOAuth.CompleteCallback(ctx, c, discordLoginProvider)
	if err != nil {
		return nil, discordError(c, err)
	}
	login := &DiscordLogin{RedirectTo: result.RedirectTo}

	user := &entities.User{}
	if err := db.DB.WithContext(ctx).Where("discord_id = ?", result.Identity.Subject).First(user).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return login, ErrUserNotFound
		}
		_ = c.Error(err)
		return login, ErrServer
	}

	// The pipeline asks accounts with TOTP for a code, as after a password.
	outcome, err := loginPipeline.Complete(ctx, noxauth.PrimaryResult{
		Subject:     user.ID.String(),
		Method:      "social",
		Provider:    "discord",
		SessionType: entities.SessionTypeBrowser,
		AMR:         []string{"discord"},
		ClientIP:    c.ClientIP(),
		UserAgent:   c.Request.UserAgent(),
		RefreshTTL:  browserSessionTTL,
		MFAEnrolled: user.HasTwoFactor(),
		MFAMethods:  []string{totpMethod},
	})
	if err != nil {
		return login, noxError(c, err, ErrUserOtpWrong)
	}
	if outcome.Status == noxauth.StatusMFARequired {
		state, rstErr := pendingMFAState(c, user.ID.String(), "", outcome.Challenge)
		if rstErr != nil {
			return login, rstErr
		}
		login.MFAState = state
		return login, nil
	}
	pair, rstErr := tokenPairFrom(outcome.Tokens)
	if rstErr != nil {
		return login, rstErr
	}
	addUserToSentry(user, c)
	login.Tokens = pair
	return login, nil
}

// BeginDiscordLink returns Discord's authorize URL for linking the user's account. The link
// stays bound to session, which must still be fresh when Discord sends the browser back.
func BeginDiscordLink(c *gin.Context, user *entities.User, session *entities.RefreshToken, redirectTo string) (string, *errors.RstError) {
	url, err := discordOAuth.BeginLink(c.Request.Context(), c, discordLinkProvider, user.ID.String(), session.ID.String(), redirectTo)
	if err != nil {
		return "", discordError(c, err)
	}
	return url, nil
}

// DiscordLink is how a Discord link came back.
type DiscordLink struct {
	RedirectTo  string         // the URL the link began with
	UserID      uuid.UUID      // the account the link began on
	User        *entities.User // that account, if its session still allows the link
	DiscordID   string
	DiscordName string
}

// CompleteDiscordLink checks the link Discord sent the browser back from. It returns nil if the
// callback is not one of this browser's links or Discord does not confirm the account;
// otherwise RedirectTo is set, also when the link is refused.
func CompleteDiscordLink(c *gin.Context) (*DiscordLink, *errors.RstError) {
	ctx := c.Request.Context()
	result, err := discordOAuth.CompleteCallback(ctx, c, discordLinkProvider)
	if err != nil {
		return nil, discordError(c, err)
	}
	discriminator, _ := result.Identity.Raw["discriminator"].(string)
	link := &DiscordLink{
		RedirectTo:  result.RedirectTo,
		DiscordID:   result.Identity.Subject,
		DiscordName: result.Identity.Username + "#" + discriminator,
	}
	userID, userErr := uuid.Parse(result.LinkSubject)
	sessionID, sessionErr := uuid.Parse(result.LinkSessionID)
	if userErr != nil || sessionErr != nil {
		return link, ErrInvalidState
	}
	link.UserID = userID

	// A navigation from Discord carries no access token and no Origin of ours, so the browser
	// session the link began in must vouch for it: still signed in, and signed in recently.
	session := &entities.RefreshToken{}
	if err := db.DB.WithContext(ctx).Where("id = ?", sessionID).First(session).Error; err != nil {
		if !stdErrors.Is(err, gorm.ErrRecordNotFound) {
			_ = c.Error(err)
		}
		return link, ErrUnauthorized
	}
	now := time.Now()
	if session.UserID != userID || session.IsRevoked || !session.ExpiresAt.After(now) || session.SessionType != entities.SessionTypeBrowser {
		return link, ErrUnauthorized
	}
	if !hasRecentBrowserSessionAuthTime(session.AuthTime, now) {
		return link, ErrRecentAuthenticationRequired
	}
	user, rstErr := loadAuthorizedUser(c, userID)
	if rstErr != nil {
		return link, rstErr
	}
	link.User = user
	return link, nil
}

func discordError(c *gin.Context, err error) *errors.RstError {
	if stdErrors.Is(err, noxauth.ErrRedirectInvalid) {
		return ErrInvalidRedirectUrl
	}
	return noxError(c, err, ErrInvalidCredentials)
}

package auth

import (
	"context"
	"net/http"
	"net/url"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// DesktopSessionTTL is how long a linked desktop app stays signed in without refreshing.
// Every refresh moves the expiry forward again.
const DesktopSessionTTL = 60 * 24 * time.Hour

const desktopDeviceNameMaxLength = 64

const (
	ConnectorWriteMaxPerMinute = 60
	ConnectorWriteKeyPrefix    = "rate:connector:"
)

var ErrDesktopRequestFromBrowser = errors.New(4006, *ErrPackageAuth, 403, "", "Desktop endpoints do not accept browser requests")

// NormalizeDesktopDeviceName keeps a self-reported device name short and printable.
func NormalizeDesktopDeviceName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if runes := []rune(name); len(runes) > desktopDeviceNameMaxLength {
		name = string(runes[:desktopDeviceNameMaxLength])
	}
	return strings.TrimSpace(name)
}

// IsNonBrowserRequest reports whether a request carries none of the headers browsers add.
// Desktop credentials are only ever handled outside a browser, so their endpoints insist on it.
func IsNonBrowserRequest(r *http.Request) bool {
	return r != nil && !requestCarriesBrowserOriginContext(r) && !requestLooksLikeBrowser(r)
}

// CreateDesktopSessionForUser creates a desktop session directly. Apps link through the passive
// login (devicelogin.go); tests use this to sign one in.
func CreateDesktopSessionForUser(c *gin.Context, user *entities.User, deviceName string) (*TokenPair, *errors.RstError) {
	pair, err := issueSession(c, user, entities.SessionTypeDesktop, NormalizeDesktopDeviceName(deviceName), DesktopSessionTTL)
	if err != nil {
		return nil, err
	}
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventLoginSuccess, UserID: &user.ID, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: true, Details: map[string]any{"session_id": pair.SessionID.String(), "session_type": entities.SessionTypeDesktop}})
	return pair, nil
}

// RefreshDesktopSession rotates a desktop refresh token and moves the session's expiry forward.
// Browser refresh tokens are refused here, and desktop ones by the cookie endpoint.
func RefreshDesktopSession(c *gin.Context, refreshToken string) (*TokenPair, *errors.RstError) {
	return refreshSession(c, refreshToken, DesktopSessionTTL, entities.SessionTypeDesktop)
}

// LogoutDesktopSession revokes the desktop session the refresh token belongs to.
func LogoutDesktopSession(c *gin.Context, refreshToken string) *errors.RstError {
	session, current, err := findSessionByRefreshToken(db.DB.WithContext(c.Request.Context()), refreshToken, false)
	if err != nil {
		return errors.NewDBErrorFromError(err)
	}
	if session == nil || !current || session.SessionType != entities.SessionTypeDesktop {
		return ErrInvalidToken
	}
	if session.IsRevoked {
		return nil
	}
	if err := sessions.RevokeSession(c.Request.Context(), session.ID.String(), session.UserID.String(), c.ClientIP()); err != nil {
		return errors.NewDBErrorFromError(err)
	}
	return nil
}

// RequireDesktopAuth authenticates a linked desktop app: the access token of a desktop
// session, from a request without browser headers.
func RequireDesktopAuth(ctx *gin.Context) (*entities.User, *entities.RefreshToken, *errors.RstError) {
	if !IsNonBrowserRequest(ctx.Request) {
		return nil, nil, ErrUnauthorized
	}
	p, err := requireSessionTypes(ctx, entities.SessionTypeDesktop)
	if err != nil {
		return nil, nil, err
	}
	session := principalSession(p)
	return session.user, session.session, nil
}

// JournalCommanderHeader names the commander whose journal a connector upload comes from,
// percent-encoded. The desktop app sends it with every upload.
const JournalCommanderHeader = "X-RST-Commander"

// JournalCommander is the commander an upload's journal belongs to, "" when it names none.
func JournalCommander(ctx *gin.Context) string {
	raw := ctx.GetHeader(JournalCommanderHeader)
	name, err := url.PathUnescape(raw)
	if err != nil {
		name = raw
	}
	return strings.TrimSpace(name)
}

// RequireOwnCommander refuses an upload from the journal of a commander that is none of the
// user's (User.HasCommander). Uploads without the header pass: desktop apps from before it and
// API tokens don't send it, and a journal may not have named its commander yet.
func RequireOwnCommander(ctx *gin.Context, user *entities.User) *errors.RstError {
	name := JournalCommander(ctx)
	if name == "" || user.HasCommander(name) {
		return nil
	}
	return ErrOtherCommander
}

// ListDesktopSessions returns the user's linked desktop apps that are still signed in.
func ListDesktopSessions(ctx context.Context, userID uuid.UUID) ([]entities.RefreshToken, error) {
	var sessions []entities.RefreshToken
	err := db.DB.WithContext(ctx).
		Where("user_id = ? AND session_type = ? AND is_revoked = ? AND expires_at > ?", userID, entities.SessionTypeDesktop, false, time.Now()).
		Order("created_at DESC").
		Find(&sessions).Error
	return sessions, err
}

// RevokeDesktopSessionForUser signs out one of the user's linked desktop apps.
func RevokeDesktopSessionForUser(ctx context.Context, userID uuid.UUID, sessionID uuid.UUID, clientIP string) *errors.RstError {
	session := &entities.RefreshToken{}
	if err := db.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND session_type = ?", sessionID, userID, entities.SessionTypeDesktop).First(session).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return ErrInvalidSession
		}
		return errors.NewDBErrorFromError(err)
	}
	if session.IsRevoked {
		return nil
	}
	if err := sessions.RevokeSession(ctx, session.ID.String(), userID.String(), clientIP); err != nil {
		return errors.NewDBErrorFromError(err)
	}
	return nil
}

// AllowConnectorWrite is a fixed one-minute window per key (the desktop session, or the user
// for other callers). Without Redis every write is allowed.
func AllowConnectorWrite(ctx context.Context, key string) bool {
	return allowInFixedWindow(ctx, ConnectorWriteKeyPrefix+key, ConnectorWriteMaxPerMinute, time.Minute)
}

func allowInFixedWindow(ctx context.Context, key string, max int, window time.Duration) bool {
	if cache.Redis == nil {
		return true
	}
	count, err := cache.Redis.Incr(ctx, key).Result()
	if err != nil {
		return true
	}
	if count == 1 {
		_ = cache.Redis.Expire(ctx, key, window).Err()
	}
	return count <= int64(max)
}

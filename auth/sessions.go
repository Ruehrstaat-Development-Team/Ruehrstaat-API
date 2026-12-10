package auth

import (
	"context"
	stdErrors "errors"
	"fmt"
	"os"
	"slices"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/util"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	noxauth "github.com/sevenitynet/octanox/auth"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// browserSessionTTL is how long a website sign-in lasts; refreshing does not extend it.
	browserSessionTTL = 30 * 24 * time.Hour
	refreshCookieName = "refresh_token"
	principalChecked  = "auth.principalChecked"
)

// sessions issues, refreshes and revokes all sign-ins. Set by InitializeSessions.
var sessions *noxauth.SessionManager

// InitializeSessions sets up the session manager. Access tokens keep the issuer, audience and
// secret of the tokens issued before, so live ones stay valid.
func InitializeSessions(audit noxauth.AuditSink) error {
	manager, err := noxauth.NewSessionManager(noxauth.SessionConfig{
		AccessSecret: []byte(os.Getenv("JWT_IDENTITY_SECRET")),
		SigningAlg:   noxauth.AlgHS512,
		// Access tokens issued before HS512 are HS256. HS256 can be dropped from this list once
		// one AccessTTL has passed since HS512 was deployed.
		VerifySigningAlgs:  []string{noxauth.AlgHS512, noxauth.AlgHS256},
		Issuer:             "Ruehrstaat Auth",
		Audience:           "ruehrstaat.org",
		AccessTTL:          time.Hour,
		RefreshTTL:         browserSessionTTL,
		DefaultSessionType: entities.SessionTypeBrowser,
		Store:              sessionStore{},
		Audit:              audit,
	})
	if err != nil {
		return fmt.Errorf("session manager: %w", err)
	}
	sessions = manager
	return nil
}

// sessionPrincipal is what ValidateSession attaches to a Principal: the rows it checked.
type sessionPrincipal struct {
	user    *entities.User
	session *entities.RefreshToken
}

// Middleware authenticates the bearer access token once per request, so the Require* helpers
// find its Principal. Requests without a valid token go on unauthenticated.
func Middleware(c *gin.Context) {
	if _, err := requestPrincipal(c); err != nil {
		errors.MiddlewareAbortWithError(c, err)
		return
	}
	c.Next()
}

// requestPrincipal returns the request's authenticated session, nil without one. It
// authenticates on first use, so the helpers also work on routes mounted without Middleware.
func requestPrincipal(c *gin.Context) (*noxauth.Principal, *errors.RstError) {
	if _, checked := c.Get(principalChecked); !checked {
		c.Set(principalChecked, true)
		if sessions == nil {
			return nil, nil
		}
		if _, err := sessions.Authenticate(c); err != nil {
			_ = c.Error(err)
			return nil, ErrServer
		}
	}
	p, ok := noxauth.PrincipalFromContext(c)
	if !ok {
		return nil, nil
	}
	if _, isSession := p.Extra.(*sessionPrincipal); !isSession {
		// An API token's principal (AuthenticateApiToken) is no session.
		return nil, nil
	}
	return p, nil
}

// principalSession is what ValidateSession attached to every Principal it accepted.
func principalSession(p *noxauth.Principal) *sessionPrincipal {
	return p.Extra.(*sessionPrincipal)
}

// CreateTokenPairForUser creates a website session directly. Sign-ins go through loginPipeline;
// tests use this to sign one in.
func CreateTokenPairForUser(c *gin.Context, user *entities.User) (*TokenPair, *errors.RstError) {
	return issueSession(c, user, entities.SessionTypeBrowser, "", browserSessionTTL)
}

func issueSession(c *gin.Context, user *entities.User, sessionType string, deviceName string, ttl time.Duration) (*TokenPair, *errors.RstError) {
	pair, err := sessions.Issue(c.Request.Context(), noxauth.IssueParams{
		Subject:     user.ID.String(),
		SessionType: sessionType,
		RefreshTTL:  ttl,
		ClientIP:    c.ClientIP(),
		UserAgent:   c.Request.UserAgent(),
		Extra:       deviceName,
	})
	if err != nil {
		return nil, errors.NewDBErrorFromError(err)
	}
	addUserToSentry(user, c)
	return tokenPairFrom(pair)
}

func tokenPairFrom(pair *noxauth.TokenPair) (*TokenPair, *errors.RstError) {
	sessionID, err := uuid.Parse(pair.SessionID)
	if err != nil {
		return nil, errors.NewFromError(err)
	}
	return &TokenPair{RefreshToken: pair.RefreshToken, IdenityToken: pair.AccessToken, ExpiresAt: pair.AccessExpiresAt.Unix(), SessionID: sessionID}, nil
}

// Refresh rotates a website refresh token. Only browser sessions refresh here.
func Refresh(c *gin.Context, refreshToken string) (*TokenPair, *errors.RstError) {
	return refreshSession(c, refreshToken, browserSessionTTL, entities.SessionTypeBrowser)
}

func refreshSession(c *gin.Context, refreshToken string, nextTTL time.Duration, sessionType string) (*TokenPair, *errors.RstError) {
	pair, err := sessions.Refresh(c.Request.Context(), refreshToken, nextTTL, c.ClientIP(), sessionType)
	if err != nil {
		var authErr *noxauth.AuthError
		if stdErrors.Is(err, noxauth.ErrBanned) {
			return nil, ErrUserBanned
		}
		if stdErrors.As(err, &authErr) {
			return nil, ErrUsedRefreshToken
		}
		return nil, errors.NewDBErrorFromError(err)
	}
	result, rstErr := tokenPairFrom(pair)
	if rstErr != nil {
		return nil, rstErr
	}
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventTokenRefresh, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: true, Details: map[string]any{"session_id": pair.SessionID, "session_type": pair.SessionType}})
	return result, nil
}

// Logout signs out the session of the given refresh token, or all of the user's sessions.
func Logout(c *gin.Context, refreshToken string, all bool) *errors.RstError {
	ctx := c.Request.Context()
	session, current, err := findSessionByRefreshToken(db.DB.WithContext(ctx), refreshToken, false)
	if err != nil {
		return errors.NewDBErrorFromError(err)
	}
	if session == nil {
		return ErrUsedRefreshToken
	}

	now := time.Now()
	live := !session.IsRevoked && session.ExpiresAt.After(now)
	if !current && !withinRefreshGrace(session, refreshToken, now) {
		// An already rotated token: handled like a replay at the refresh endpoint.
		if live {
			_ = sessions.RevokeAllSessions(ctx, session.UserID.String(), c.ClientIP())
		}
		return ErrUsedRefreshToken
	}

	if all {
		if !live || session.SessionType != entities.SessionTypeBrowser {
			return ErrUsedRefreshToken
		}
		if err := sessions.RevokeAllSessions(ctx, session.UserID.String(), c.ClientIP()); err != nil {
			return errors.NewDBErrorFromError(err)
		}
		return nil
	}

	if err := sessions.RevokeSession(ctx, session.ID.String(), session.UserID.String(), c.ClientIP()); err != nil {
		return errors.NewDBErrorFromError(err)
	}
	logging.LogLogout(session.UserID, c.ClientIP(), false)
	return nil
}

// sessionStore keeps the octanox sessions in refresh_tokens. token_hash is util.HashToken (SHA-512
// hex, the same as octanox's DefaultTokenHash) of the raw refresh token. The JWT refresh tokens
// issued before were stored the same way, so a legacy cookie is found by its hash and rotated into
// an opaque token on its first use.
type sessionStore struct{}

var _ noxauth.TypedSessionStore = sessionStore{}

func (sessionStore) CreateSession(ctx context.Context, rec noxauth.SessionRecord, rawRefreshToken string) (string, error) {
	userID, err := uuid.Parse(rec.Subject)
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	issuedAt := rec.IssuedAt
	expiresAt := rec.ExpiresAt
	if rec.SessionType == entities.SessionTypeDesktop {
		// The device login issues desktop sessions with the manager's default TTL; a desktop
		// session always lasts DesktopSessionTTL, as every refresh extends it to.
		expiresAt = issuedAt.Add(DesktopSessionTTL)
	}
	session := &entities.RefreshToken{
		ID:          uuid.New(),
		UserID:      userID,
		TokenHash:   util.HashToken(rawRefreshToken),
		ExpiresAt:   expiresAt,
		LastUsedAt:  &issuedAt,
		AuthTime:    rec.AuthTime,
		ClientIP:    rec.ClientIP,
		UserAgent:   rec.UserAgent,
		SessionType: rec.SessionType,
		AMR:         rec.AMR,
	}
	// A device name comes as Extra from CreateDesktopSessionForUser, and in the device login's
	// metadata from a passive login.
	name, _ := rec.Extra.(string)
	if meta, ok := rec.Extra.(map[string]any); ok {
		name, _ = meta[deviceNameMeta].(string)
	}
	if name != "" {
		session.DeviceName = &name
	}
	if err := db.DB.WithContext(ctx).Create(session).Error; err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	return session.ID.String(), nil
}

func (s sessionStore) RotateSession(ctx context.Context, rawRefreshToken string, now time.Time, newRawRefreshToken string, nextTTL time.Duration) (*noxauth.RotateResult, error) {
	return s.RotateSessionForTypes(ctx, rawRefreshToken, now, newRawRefreshToken, nextTTL, nil)
}

// RotateSessionForTypes swaps the refresh token of a live session. Only desktop sessions slide
// their expiry by nextTTL. Every replaced token is kept in consumed_refresh_tokens: presenting
// the one replaced last within RefreshReplayRaceGracePeriod of the rotation is refused as a race
// between two refreshes, any other is a replay and the manager revokes all of the user's sessions.
func (sessionStore) RotateSessionForTypes(ctx context.Context, rawRefreshToken string, now time.Time, newRawRefreshToken string, nextTTL time.Duration, allowedTypes []string) (*noxauth.RotateResult, error) {
	result := &noxauth.RotateResult{Match: noxauth.MatchInvalid}
	var blocked *errors.RstError
	var userID uuid.UUID
	err := db.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		session, current, err := findSessionByRefreshToken(tx, rawRefreshToken, true)
		if err != nil || session == nil {
			return err
		}
		result.Session = sessionRecord(session)
		switch {
		case session.IsRevoked:
			return nil
		case !session.ExpiresAt.After(now):
			result.Match = noxauth.MatchExpired
			return nil
		case !current && withinRefreshGrace(session, rawRefreshToken, now):
			result.Match = noxauth.MatchGraceRejected
			return nil
		case !current:
			result.Match = noxauth.MatchReused
			return nil
		case len(allowedTypes) > 0 && !slices.Contains(allowedTypes, session.SessionType):
			result.Match = noxauth.MatchTypeDisallowed
			return nil
		}

		user := &entities.User{}
		if err := tx.Where("id = ?", session.UserID).First(user).Error; err != nil {
			if stdErrors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if blocked = CheckUserLoginAllowance(user); blocked != nil {
			userID = user.ID
			return nil
		}

		updates := map[string]any{
			"token_hash":          util.HashToken(newRawRefreshToken),
			"previous_token_hash": session.TokenHash,
			"last_used_at":        now,
		}
		if session.SessionType == entities.SessionTypeDesktop {
			session.ExpiresAt = now.Add(nextTTL)
			updates["expires_at"] = session.ExpiresAt
			// The session lives longer now, so its earlier tokens must stay detectable as long.
			if err := tx.Model(&entities.ConsumedRefreshToken{}).Where("session_id = ?", session.ID).Update("expires_at", session.ExpiresAt).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&entities.RefreshToken{}).Where("id = ?", session.ID).Updates(updates).Error; err != nil {
			return err
		}
		consumed := &entities.ConsumedRefreshToken{TokenHash: session.TokenHash, SessionID: session.ID, ConsumedAt: now, ExpiresAt: session.ExpiresAt}
		if err := tx.Create(consumed).Error; err != nil {
			return err
		}
		result.Match = noxauth.MatchCurrent
		result.Session = sessionRecord(session)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("rotate session: %w", err)
	}
	if result.Match == noxauth.MatchCurrent {
		// Tokens of sessions that have expired since are no longer worth remembering.
		if err := db.DB.WithContext(ctx).Where("expires_at < ?", now).Delete(&entities.ConsumedRefreshToken{}).Error; err != nil {
			authLog.Printf("delete expired consumed refresh tokens: %v", err)
		}
	}
	if blocked != nil {
		// A banned or deactivated user keeps no session.
		if err := RevokeAllSessionsForUserTx(ctx, db.DB, userID); err != nil {
			return nil, fmt.Errorf("revoke sessions of blocked user: %w", err)
		}
		if blocked == ErrUserBanned {
			return nil, noxauth.ErrBanned
		}
		return nil, noxauth.ErrNotActivated
	}
	return result, nil
}

// ValidateSession accepts an access token only while its session is live and its user may sign
// in. Session type and auth time come from the row: access tokens issued before octanox carry
// neither.
func (sessionStore) ValidateSession(ctx context.Context, p *noxauth.Principal, _ time.Time) (*noxauth.Principal, error) {
	sessionID, err := uuid.Parse(p.SessionID)
	if err != nil {
		return nil, nil
	}
	userID, err := uuid.Parse(p.Subject)
	if err != nil {
		return nil, nil
	}

	session := &entities.RefreshToken{}
	if err := db.DB.WithContext(ctx).Where("id = ? AND user_id = ?", sessionID, userID).First(session).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load session: %w", err)
	}
	if session.IsRevoked || !session.ExpiresAt.After(time.Now()) {
		return nil, nil
	}

	user := &entities.User{}
	if err := db.DB.WithContext(ctx).Where("id = ?", userID).First(user).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load session user: %w", err)
	}
	if CheckUserLoginAllowance(user) != nil {
		return nil, nil
	}

	p.SessionType = session.SessionType
	p.AuthTime = session.AuthTime
	p.AMR = session.AMR
	p.Extra = &sessionPrincipal{user: user, session: session}
	return p, nil
}

func (sessionStore) RevokeSession(ctx context.Context, sessionID string) error {
	id, err := uuid.Parse(sessionID)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	if err := db.DB.WithContext(ctx).Model(&entities.RefreshToken{}).Where("id = ?", id).Update("is_revoked", true).Error; err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

func (sessionStore) RevokeAllSessions(ctx context.Context, subject string) error {
	userID, err := uuid.Parse(subject)
	if err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if err := RevokeAllSessionsForUserTx(ctx, db.DB, userID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	return nil
}

func (sessionStore) UpdateAuthTime(ctx context.Context, sessionID string, authTime time.Time, amr []string) error {
	id, err := uuid.Parse(sessionID)
	if err != nil {
		return fmt.Errorf("update auth time: %w", err)
	}
	updates := map[string]any{"auth_time": authTime, "amr": pq.StringArray(amr)}
	if err := db.DB.WithContext(ctx).Model(&entities.RefreshToken{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return fmt.Errorf("update auth time: %w", err)
	}
	return nil
}

// RevokeAllSessionsForUserTx signs the user out everywhere inside tx, for changes that must not
// commit without it (password change and reset, ban).
func RevokeAllSessionsForUserTx(ctx context.Context, tx *gorm.DB, userID uuid.UUID) error {
	return tx.WithContext(ctx).Model(&entities.RefreshToken{}).Where("user_id = ?", userID).Update("is_revoked", true).Error
}

// findSessionByRefreshToken finds the session whose current (current == true) or an already
// consumed refresh token this is; nil when there is none.
func findSessionByRefreshToken(tx *gorm.DB, rawRefreshToken string, lock bool) (*entities.RefreshToken, bool, error) {
	if rawRefreshToken == "" {
		return nil, false, nil
	}
	hash := util.HashToken(rawRefreshToken)
	for i, condition := range []string{"token_hash = ?", "id = (SELECT session_id FROM consumed_refresh_tokens WHERE token_hash = ?)"} {
		query := tx
		if lock {
			query = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		session := &entities.RefreshToken{}
		err := query.Where(condition, hash).First(session).Error
		if err == nil {
			return session, i == 0, nil
		}
		if !stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, err
		}
	}
	return nil, false, nil
}

// withinRefreshGrace reports whether rawRefreshToken is the one the session's last rotation
// replaced, so recently that it still comes from a refresh racing that rotation.
func withinRefreshGrace(session *entities.RefreshToken, rawRefreshToken string, now time.Time) bool {
	return session.PreviousTokenHash != nil && *session.PreviousTokenHash == util.HashToken(rawRefreshToken) &&
		session.LastUsedAt != nil && !session.LastUsedAt.Add(RefreshReplayRaceGracePeriod).Before(now)
}

func sessionRecord(session *entities.RefreshToken) noxauth.SessionRecord {
	return noxauth.SessionRecord{
		SessionID:   session.ID.String(),
		Subject:     session.UserID.String(),
		SessionType: session.SessionType,
		AuthTime:    session.AuthTime,
		AMR:         session.AMR,
		IssuedAt:    session.CreatedAt,
		ExpiresAt:   session.ExpiresAt,
		ClientIP:    session.ClientIP,
		UserAgent:   session.UserAgent,
	}
}

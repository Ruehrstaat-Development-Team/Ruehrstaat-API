package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/util"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func TestHasRecentBrowserSessionAuthTime(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name     string
		authTime time.Time
		want     bool
	}{
		{name: "zero auth time", authTime: time.Time{}, want: false},
		{name: "fresh auth time", authTime: now.Add(-(FreshBrowserSessionMaxAge - time.Minute)), want: true},
		{name: "stale auth time", authTime: now.Add(-(FreshBrowserSessionMaxAge + time.Second)), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasRecentBrowserSessionAuthTime(tt.authTime, now); got != tt.want {
				t.Fatalf("hasRecentBrowserSessionAuthTime() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRateLimitIdentifierWithClientIP(t *testing.T) {
	tests := []struct {
		name       string
		identifier string
		clientIP   string
		want       string
	}{
		{name: "with ipv4", identifier: "user@example.com", clientIP: "203.0.113.10", want: "user@example.com|ip:203.0.113.10"},
		{name: "trims and normalizes ipv6", identifier: "user@example.com", clientIP: " 2001:db8::1 ", want: "user@example.com|ip:2001:db8::1"},
		{name: "falls back when ip missing", identifier: "user@example.com", clientIP: "", want: "user@example.com|ip:unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rateLimitIdentifierWithClientIP(tt.identifier, tt.clientIP); got != tt.want {
				t.Fatalf("rateLimitIdentifierWithClientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPasswordResetRequestRateLimitCountsRequestsWithoutReset(t *testing.T) {
	cleanup := setupAuthTestRedis(t)
	defer cleanup()

	ctx := context.Background()
	email := "user@example.com"
	clientIP := "203.0.113.10"

	for i := 0; i < PasswordResetRequestMaxAttempts; i++ {
		if err := CheckAndIncrementPasswordResetRequestRateLimit(ctx, email, clientIP); err != nil {
			t.Fatalf("request %d error = %v, want nil", i+1, err)
		}
	}

	if err := CheckAndIncrementPasswordResetRequestRateLimit(ctx, email, clientIP); err != ErrPasswordResetRateLimited {
		t.Fatalf("CheckAndIncrementPasswordResetRequestRateLimit() after max requests = %v, want %v", err, ErrPasswordResetRateLimited)
	}
}

func TestPasswordResetRequestRateLimitNormalizesEmail(t *testing.T) {
	cleanup := setupAuthTestRedis(t)
	defer cleanup()

	ctx := context.Background()
	clientIP := "203.0.113.10"
	variants := []string{
		"User@Example.com",
		" user@example.com ",
		"USER@example.com",
		" user@EXAMPLE.com ",
	}

	for i := 0; i < len(variants)-1; i++ {
		if err := CheckAndIncrementPasswordResetRequestRateLimit(ctx, variants[i], clientIP); err != nil {
			t.Fatalf("variant %d error = %v, want nil", i+1, err)
		}
	}

	if err := CheckAndIncrementPasswordResetRequestRateLimit(ctx, variants[len(variants)-1], clientIP); err != ErrPasswordResetRateLimited {
		t.Fatalf("CheckAndIncrementPasswordResetRequestRateLimit() with normalized variant = %v, want %v", err, ErrPasswordResetRateLimited)
	}
}

func TestLoginOtpPasswordBindingMatches(t *testing.T) {
	tests := []struct {
		name         string
		user         *entities.User
		passwordHash string
		want         bool
	}{
		{name: "matching hash", user: &entities.User{Password: "hash-1"}, passwordHash: "hash-1", want: true},
		{name: "missing hash", user: &entities.User{Password: "hash-1"}, passwordHash: "", want: false},
		{name: "changed password", user: &entities.User{Password: "hash-2"}, passwordHash: "hash-1", want: false},
		{name: "missing user", user: nil, passwordHash: "hash-1", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := loginOtpPasswordBindingMatches(tt.user, tt.passwordHash); got != tt.want {
				t.Fatalf("loginOtpPasswordBindingMatches() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRefreshRotatesAndDetectsReuse(t *testing.T) {
	user := setupSessions(t)
	first, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
	if err != nil {
		t.Fatalf("CreateTokenPairForUser() error = %v", err)
	}
	desktop, err := CreateDesktopSessionForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/passivelogin", ""), user, "PC")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}
	refresh := func(token string) (*TokenPair, *errors.RstError) {
		return Refresh(browserContext(http.MethodPost, "https://api.example/v1/auth/refresh", "", token), token)
	}

	second, err := refresh(first.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if len(second.RefreshToken) != 64 || second.RefreshToken == first.RefreshToken || second.SessionID != first.SessionID {
		t.Fatalf("Refresh() = %+v, want a new opaque token for the same session", second)
	}

	// Right after the rotation the old token comes from a refresh racing it: refused, nothing revoked.
	if _, err := refresh(first.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("Refresh() with the just rotated token error = %v, want %v", err, ErrUsedRefreshToken)
	}
	if loadSession(t, first.SessionID).IsRevoked {
		t.Fatal("a refresh race revoked the session")
	}
	third, err := refresh(second.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() with the current token after a race error = %v", err)
	}

	// Later the replaced token is a replay: all of the user's sessions end.
	db.DB.Model(&entities.RefreshToken{}).Where("id = ?", first.SessionID).Update("last_used_at", time.Now().Add(-time.Minute))
	if _, err := refresh(second.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("Refresh() replay error = %v, want %v", err, ErrUsedRefreshToken)
	}
	if !loadSession(t, first.SessionID).IsRevoked || !loadSession(t, desktop.SessionID).IsRevoked {
		t.Fatal("a refresh token replay did not revoke all of the user's sessions")
	}
	if _, err := refresh(third.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("Refresh() after replay error = %v, want %v", err, ErrUsedRefreshToken)
	}
}

func TestRefreshRotatesLegacyRefreshJWTCookie(t *testing.T) {
	user := setupSessions(t)

	// Refresh cookies used to be JWTs, stored by the SHA-512 of the whole token.
	sessionID := uuid.New()
	now := time.Now()
	legacy, signErr := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "Ruehrstaat Auth", "aud": "ruehrstaat.org", "sub": user.ID.String(), "sid": sessionID.String(),
		"exp": now.Add(29 * 24 * time.Hour).Unix(), "iat": now.Unix(), "nbf": now.Unix(), "jti": uuid.NewString(),
	}).SignedString([]byte(strings.Repeat("r", 32)))
	if signErr != nil {
		t.Fatal(signErr)
	}
	insertSession(t, sessionID, user.ID, entities.SessionTypeBrowser, legacy)

	pair, err := Refresh(browserContext(http.MethodPost, "https://api.example/v1/auth/refresh", "", legacy), legacy)
	if err != nil {
		t.Fatalf("Refresh() with a legacy cookie error = %v", err)
	}
	if pair.SessionID != sessionID || len(pair.RefreshToken) != 64 {
		t.Fatalf("Refresh() = %+v, want an opaque token for the legacy session", pair)
	}
	session := loadSession(t, sessionID)
	if session.TokenHash != util.HashToken(pair.RefreshToken) || session.PreviousTokenHash == nil || *session.PreviousTokenHash != util.HashToken(legacy) {
		t.Fatalf("session hashes = %q / %v, want the new token current and the legacy one previous", session.TokenHash, session.PreviousTokenHash)
	}
	if got, err := RequireSessionBoundAuth(browserContext(http.MethodGet, "https://api.example/v1/users/@me", pair.IdenityToken, pair.RefreshToken)); err != nil || got.ID != user.ID {
		t.Fatalf("RequireSessionBoundAuth() after migration = %v, %v; want the user", got, err)
	}
}

func TestLogoutRevokesSessions(t *testing.T) {
	user := setupSessions(t)
	login := func() *TokenPair {
		pair, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
		if err != nil {
			t.Fatalf("CreateTokenPairForUser() error = %v", err)
		}
		return pair
	}
	first, second := login(), login()

	if err := Logout(browserContext(http.MethodPost, "https://api.example/v1/auth/logout", "", first.RefreshToken), first.RefreshToken, false); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if !loadSession(t, first.SessionID).IsRevoked || loadSession(t, second.SessionID).IsRevoked {
		t.Fatal("Logout() did not revoke exactly its own session")
	}
	// The access token of a revoked session stops working at once.
	if _, err := RequireSessionBoundAuth(browserContext(http.MethodGet, "https://api.example/v1/users/@me", first.IdenityToken, first.RefreshToken)); err != ErrUnauthorized {
		t.Fatalf("RequireSessionBoundAuth() after logout error = %v, want %v", err, ErrUnauthorized)
	}

	third := login()
	if err := Logout(browserContext(http.MethodPost, "https://api.example/v1/auth/logout/all", "", second.RefreshToken), second.RefreshToken, true); err != nil {
		t.Fatalf("Logout(all) error = %v", err)
	}
	if !loadSession(t, second.SessionID).IsRevoked || !loadSession(t, third.SessionID).IsRevoked {
		t.Fatal("Logout(all) left a session signed in")
	}
}

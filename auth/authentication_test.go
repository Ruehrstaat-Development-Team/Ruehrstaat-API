package auth

import (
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

func TestOlderRefreshTokenIsAReplay(t *testing.T) {
	tests := []struct {
		name    string
		present func(token string) *errors.RstError
	}{
		{name: "refresh", present: func(token string) *errors.RstError {
			_, err := Refresh(browserContext(http.MethodPost, "https://api.example/v1/auth/refresh", "", token), token)
			return err
		}},
		{name: "logout", present: func(token string) *errors.RstError {
			return Logout(browserContext(http.MethodPost, "https://api.example/v1/auth/logout", "", token), token, false)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user := setupSessions(t)
			first, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
			if err != nil {
				t.Fatalf("CreateTokenPairForUser() error = %v", err)
			}
			other, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
			if err != nil {
				t.Fatalf("CreateTokenPairForUser() error = %v", err)
			}
			// Someone holding the first token rotates it twice before the client comes back with it.
			token := first.RefreshToken
			for range 2 {
				next, err := Refresh(browserContext(http.MethodPost, "https://api.example/v1/auth/refresh", "", token), token)
				if err != nil {
					t.Fatalf("Refresh() error = %v", err)
				}
				token = next.RefreshToken
			}

			// Still within the race grace period, but it is not the token replaced last.
			if err := tt.present(first.RefreshToken); err != ErrUsedRefreshToken {
				t.Fatalf("%s with a token two rotations old error = %v, want %v", tt.name, err, ErrUsedRefreshToken)
			}
			if !loadSession(t, first.SessionID).IsRevoked || !loadSession(t, other.SessionID).IsRevoked {
				t.Fatal("a replayed older refresh token did not revoke all of the user's sessions")
			}
		})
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

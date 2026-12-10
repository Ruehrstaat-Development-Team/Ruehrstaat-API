package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/util"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// setupSessions gives a test the auth tables, Redis, one user and the session manager.
func setupSessions(t *testing.T) *entities.User {
	t.Helper()
	user := authtest.Setup(t)
	if err := InitializeSessions(nil); err != nil {
		t.Fatalf("InitializeSessions() error = %v", err)
	}
	t.Cleanup(func() { sessions = nil })
	return user
}

// browserContext builds a request the way the website sends it.
func browserContext(method string, target string, bearer string, refreshCookie string) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(method, target, nil)
	ctx.Request.Header.Set("User-Agent", "Mozilla/5.0")
	ctx.Request.Header.Set("Accept", "application/json")
	ctx.Request.Header.Set("Origin", "https://app.example")
	if bearer != "" {
		ctx.Request.Header.Set("Authorization", "Bearer "+bearer)
	}
	if refreshCookie != "" {
		ctx.Request.AddCookie(&http.Cookie{Name: "refresh_token", Value: refreshCookie})
	}
	return ctx
}

// insertSession stores a session the way the code before octanox left it.
func insertSession(t *testing.T, id uuid.UUID, userID uuid.UUID, sessionType string, rawRefreshToken string) {
	t.Helper()
	now := time.Now()
	if err := db.DB.Create(&entities.RefreshToken{ID: id, UserID: userID, TokenHash: util.HashToken(rawRefreshToken), ExpiresAt: now.Add(24 * time.Hour), LastUsedAt: &now, AuthTime: now, SessionType: sessionType}).Error; err != nil {
		t.Fatalf("failed to insert session: %v", err)
	}
}

// legacyAccessToken is an access token as issued before octanox: HS256, no "st" or "auth_time" claim.
func legacyAccessToken(t *testing.T, userID uuid.UUID, sessionID *uuid.UUID) string {
	t.Helper()
	now := time.Now()
	claims := jwt.MapClaims{"iss": "Ruehrstaat Auth", "aud": "ruehrstaat.org", "sub": userID.String(), "exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "nbf": now.Unix(), "jti": uuid.NewString()}
	if sessionID != nil {
		claims["sid"] = sessionID.String()
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(os.Getenv("JWT_IDENTITY_SECRET")))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestRequireSessionBoundAuthBindsAccessTokenToRefreshCookie(t *testing.T) {
	user := setupSessions(t)
	login := func() *TokenPair {
		pair, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
		if err != nil {
			t.Fatalf("CreateTokenPairForUser() error = %v", err)
		}
		return pair
	}
	first, second := login(), login()

	tests := []struct {
		name    string
		bearer  string
		cookie  string
		wantErr bool
	}{
		{name: "token with its own session's cookie", bearer: first.IdenityToken, cookie: first.RefreshToken},
		{name: "token without cookie", bearer: first.IdenityToken, wantErr: true},
		{name: "token with another session's cookie", bearer: first.IdenityToken, cookie: second.RefreshToken, wantErr: true},
		{name: "cookie without token", cookie: first.RefreshToken, wantErr: true},
		{name: "forged token", bearer: first.IdenityToken + "x", cookie: first.RefreshToken, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RequireSessionBoundAuth(browserContext(http.MethodGet, "https://api.example/v1/users/@me", tt.bearer, tt.cookie))
			if tt.wantErr {
				if err != ErrUnauthorized {
					t.Fatalf("RequireSessionBoundAuth() error = %v, want %v", err, ErrUnauthorized)
				}
				return
			}
			if err != nil || got.ID != user.ID {
				t.Fatalf("RequireSessionBoundAuth() = %v, %v; want the user", got, err)
			}
		})
	}
}

func TestLegacyAccessTokensTakeSessionTypeFromDatabase(t *testing.T) {
	user := setupSessions(t)
	desktopID, browserID := uuid.New(), uuid.New()
	insertSession(t, desktopID, user.ID, entities.SessionTypeDesktop, "legacy-desktop-refresh")
	insertSession(t, browserID, user.ID, entities.SessionTypeBrowser, "legacy-browser-refresh")

	desktopToken := legacyAccessToken(t, user.ID, &desktopID)
	if got, session, err := RequireDesktopAuth(desktopContext(http.MethodGet, "https://api.example/v1/auth/desktop/me", desktopToken)); err != nil || got.ID != user.ID || session.ID != desktopID {
		t.Fatalf("RequireDesktopAuth() with a legacy token = %v, %v; want the desktop session", got, err)
	}
	// Without a type claim the token must not fall back to "browser".
	if _, err := RequireSessionBoundAuth(browserContext(http.MethodGet, "https://api.example/v1/users/@me", desktopToken, "legacy-desktop-refresh")); err != ErrUnauthorized {
		t.Fatalf("RequireSessionBoundAuth() with a legacy desktop token error = %v, want %v", err, ErrUnauthorized)
	}

	browserToken := legacyAccessToken(t, user.ID, &browserID)
	if got, err := RequireSessionBoundAuth(browserContext(http.MethodGet, "https://api.example/v1/users/@me", browserToken, "legacy-browser-refresh")); err != nil || got.ID != user.ID {
		t.Fatalf("RequireSessionBoundAuth() with a legacy browser token = %v, %v; want the user", got, err)
	}

	// Tokens from before sessions existed name none and are refused.
	if _, _, err := RequireDesktopAuth(desktopContext(http.MethodGet, "https://api.example/v1/auth/desktop/me", legacyAccessToken(t, user.ID, nil))); err != ErrUnauthorized {
		t.Fatalf("RequireDesktopAuth() without a session id error = %v, want %v", err, ErrUnauthorized)
	}

	// New tokens are HS512; the HS256 ones above stay valid until they expire.
	pair, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
	if err != nil {
		t.Fatalf("CreateTokenPairForUser() error = %v", err)
	}
	if parsed, _, err := jwt.NewParser().ParseUnverified(pair.IdenityToken, jwt.MapClaims{}); err != nil || parsed.Method.Alg() != "HS512" {
		t.Fatalf("new access token = %v, %v; want HS512", parsed, err)
	}
}

func TestRequireFreshBrowserSession(t *testing.T) {
	user := setupSessions(t)
	login := func() *TokenPair {
		pair, err := CreateTokenPairForUser(browserContext(http.MethodPost, "https://api.example/v1/auth/login", "", ""), user)
		if err != nil {
			t.Fatalf("CreateTokenPairForUser() error = %v", err)
		}
		return pair
	}
	pair, other := login(), login()
	request := func(p *TokenPair) *gin.Context {
		return browserContext(http.MethodPost, "https://api.example/v1/users/link/fido2/begin", p.IdenityToken, p.RefreshToken)
	}
	// The website does not refresh an expired access token for auth/* requests: the cookie alone counts.
	cookieOnly := func(bearer string) *gin.Context {
		return browserContext(http.MethodPut, "https://api.example/v1/auth/passivelogin", bearer, pair.RefreshToken)
	}

	if _, session, err := RequireFreshBrowserSession(request(pair)); err != nil || session.ID != pair.SessionID {
		t.Fatalf("RequireFreshBrowserSession() right after login = %v; want the session", err)
	}
	for _, bearer := range []string{"", "expired-or-forged"} {
		if _, session, err := RequireFreshBrowserSession(cookieOnly(bearer)); err != nil || session.ID != pair.SessionID {
			t.Fatalf("RequireFreshBrowserSession() with bearer %q and the cookie = %v; want the session", bearer, err)
		}
	}
	if _, _, err := RequireFreshBrowserSession(cookieOnly(other.IdenityToken)); err != ErrUnauthorized {
		t.Fatalf("RequireFreshBrowserSession() with another session's token error = %v, want %v", err, ErrUnauthorized)
	}
	crossSite := cookieOnly("")
	crossSite.Request.Header.Set("Origin", "https://evil.example")
	if _, _, err := RequireFreshBrowserSession(crossSite); err != ErrForbidden {
		t.Fatalf("RequireFreshBrowserSession() with the cookie from another site error = %v, want %v", err, ErrForbidden)
	}

	db.DB.Model(&entities.RefreshToken{}).Where("id = ?", pair.SessionID).Update("auth_time", time.Now().Add(-(FreshBrowserSessionMaxAge + time.Minute)))
	if _, _, err := RequireFreshBrowserSession(request(pair)); err != ErrRecentAuthenticationRequired {
		t.Fatalf("RequireFreshBrowserSession() on an old sign-in error = %v, want %v", err, ErrRecentAuthenticationRequired)
	}
	if _, _, err := RequireFreshBrowserSession(cookieOnly("")); err != ErrRecentAuthenticationRequired {
		t.Fatalf("RequireFreshBrowserSession() with only the cookie on an old sign-in error = %v, want %v", err, ErrRecentAuthenticationRequired)
	}
	if _, err := RequireSessionBoundAuth(request(pair)); err != nil {
		t.Fatalf("RequireSessionBoundAuth() on an old sign-in error = %v, want nil", err)
	}

	// Refreshing keeps the sign-in time.
	refreshed, err := Refresh(browserContext(http.MethodPost, "https://api.example/v1/auth/refresh", "", pair.RefreshToken), pair.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if _, _, err := RequireFreshBrowserSession(request(refreshed)); err != ErrRecentAuthenticationRequired {
		t.Fatalf("RequireFreshBrowserSession() after refresh error = %v, want %v", err, ErrRecentAuthenticationRequired)
	}
}

func TestServiceUserAgentGetsNoElevatedSession(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "198.51.100.10/32")
	user := setupSessions(t)
	serviceRequest := func(method string, target string, bearer string) *gin.Context {
		ctx := desktopContext(method, target, bearer)
		ctx.Request.RemoteAddr = "198.51.100.10:1234"
		ctx.Request.Header.Set("User-Agent", "cloudflare-access")
		return ctx
	}

	pair, err := CreateTokenPairForUser(serviceRequest(http.MethodPost, "https://api.example/v1/auth/login", ""), user)
	if err != nil {
		t.Fatalf("CreateTokenPairForUser() error = %v", err)
	}
	if got := loadSession(t, pair.SessionID).SessionType; got != entities.SessionTypeBrowser {
		t.Fatalf("session type = %q, want %q", got, entities.SessionTypeBrowser)
	}
	// Like any website session it needs its refresh cookie.
	if _, err := RequireSessionBoundAuth(serviceRequest(http.MethodGet, "https://api.example/v1/users/@me", pair.IdenityToken)); err != ErrUnauthorized {
		t.Fatalf("RequireSessionBoundAuth() with a bare bearer error = %v, want %v", err, ErrUnauthorized)
	}

	// A service session from before is accepted nowhere.
	serviceID := uuid.New()
	insertSession(t, serviceID, user.ID, "service", "service-refresh")
	serviceToken := legacyAccessToken(t, user.ID, &serviceID)
	if _, err := RequireSessionBoundAuth(serviceRequest(http.MethodGet, "https://api.example/v1/users/@me", serviceToken)); err != ErrUnauthorized {
		t.Fatalf("RequireSessionBoundAuth() with a service session error = %v, want %v", err, ErrUnauthorized)
	}
	if _, _, err := RequireDesktopAuth(serviceRequest(http.MethodGet, "https://api.example/v1/auth/desktop/me", serviceToken)); err != ErrUnauthorized {
		t.Fatalf("RequireDesktopAuth() with a service session error = %v, want %v", err, ErrUnauthorized)
	}
	if _, err := Refresh(serviceRequest(http.MethodPost, "https://api.example/v1/auth/refresh", ""), "service-refresh"); err != ErrUsedRefreshToken {
		t.Fatalf("Refresh() of a service session error = %v, want %v", err, ErrUsedRefreshToken)
	}
}

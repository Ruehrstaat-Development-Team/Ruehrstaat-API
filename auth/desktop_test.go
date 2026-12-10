package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/util"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func setupDesktopTest(t *testing.T) *entities.User {
	return setupSessions(t)
}

// desktopContext builds a request the way the desktop app sends it: no browser headers.
func desktopContext(method string, target string, bearer string) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(method, target, nil)
	ctx.Request.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	if bearer != "" {
		ctx.Request.Header.Set("Authorization", "Bearer "+bearer)
	}
	return ctx
}

func loadSession(t *testing.T, id uuid.UUID) *entities.RefreshToken {
	t.Helper()
	session := &entities.RefreshToken{}
	if err := db.DB.Where("id = ?", id).First(session).Error; err != nil {
		t.Fatalf("failed to load session: %v", err)
	}
	return session
}

func TestDesktopSessionLifecycle(t *testing.T) {
	user := setupDesktopTest(t)

	pair, err := CreateDesktopSessionForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/passivelogin", ""), user, "  Gaming-PC\n ")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}

	session := loadSession(t, pair.SessionID)
	if session.SessionType != entities.SessionTypeDesktop {
		t.Fatalf("session type = %q, want %q", session.SessionType, entities.SessionTypeDesktop)
	}
	if session.DeviceName == nil || *session.DeviceName != "Gaming-PC" {
		t.Fatalf("device name = %v, want Gaming-PC", session.DeviceName)
	}

	if got, _, err := RequireDesktopAuth(desktopContext(http.MethodGet, "https://api.example/v1/auth/desktop/me", pair.IdenityToken)); err != nil || got.ID != user.ID {
		t.Fatalf("RequireDesktopAuth() = %v, %v; want the user", got, err)
	}

	// The general guard used by every other route must not accept a desktop session.
	if _, err := RequireSessionBoundAuth(desktopContext(http.MethodGet, "https://api.example/v1/users/@me", pair.IdenityToken)); err != ErrUnauthorized {
		t.Fatalf("RequireSessionBoundAuth() with desktop bearer error = %v, want %v", err, ErrUnauthorized)
	}

	// Pretend the session is older so the refresh visibly slides the expiry.
	db.DB.Model(&entities.RefreshToken{}).Where("id = ?", pair.SessionID).Update("expires_at", time.Now().Add(time.Hour))

	refreshed, err := RefreshDesktopSession(desktopContext(http.MethodPost, "https://api.example/v1/auth/desktop/refresh", ""), pair.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshDesktopSession() error = %v", err)
	}
	if refreshed.RefreshToken == pair.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}
	if expires := loadSession(t, pair.SessionID).ExpiresAt; expires.Before(time.Now().Add(DesktopSessionTTL - time.Minute)) {
		t.Fatalf("expires_at = %v, want about now + %v", expires, DesktopSessionTTL)
	}

	// Each refresh slides the session, so tokens it replaced earlier must stay on record as long.
	db.DB.Model(&entities.ConsumedRefreshToken{}).Where("session_id = ?", pair.SessionID).Update("expires_at", time.Now().Add(time.Hour))
	if refreshed, err = RefreshDesktopSession(desktopContext(http.MethodPost, "https://api.example/v1/auth/desktop/refresh", ""), refreshed.RefreshToken); err != nil {
		t.Fatalf("second RefreshDesktopSession() error = %v", err)
	}
	var first entities.ConsumedRefreshToken
	if err := db.DB.Where("token_hash = ?", util.HashToken(pair.RefreshToken)).First(&first).Error; err != nil {
		t.Fatalf("load consumed first token: %v", err)
	}
	if first.ExpiresAt.Before(time.Now().Add(DesktopSessionTTL - time.Minute)) {
		t.Fatalf("consumed first token expires_at = %v, want the slid session expiry", first.ExpiresAt)
	}

	// Replaying the old refresh token after the grace period revokes the session.
	db.DB.Model(&entities.RefreshToken{}).Where("id = ?", pair.SessionID).Update("last_used_at", time.Now().Add(-time.Minute))
	if _, err := RefreshDesktopSession(desktopContext(http.MethodPost, "https://api.example/v1/auth/desktop/refresh", ""), pair.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("replayed RefreshDesktopSession() error = %v, want %v", err, ErrUsedRefreshToken)
	}
	if !loadSession(t, pair.SessionID).IsRevoked {
		t.Fatal("session not revoked after refresh token replay")
	}
	if _, _, err := RequireDesktopAuth(desktopContext(http.MethodGet, "https://api.example/v1/auth/desktop/me", refreshed.IdenityToken)); err != ErrUnauthorized {
		t.Fatalf("RequireDesktopAuth() after revocation error = %v, want %v", err, ErrUnauthorized)
	}
}

func TestRefreshKeepsDesktopAndBrowserSessionsApart(t *testing.T) {
	user := setupDesktopTest(t)

	desktop, err := CreateDesktopSessionForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/passivelogin", ""), user, "PC")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}
	browser, err := CreateTokenPairForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/login", ""), user)
	if err != nil {
		t.Fatalf("CreateTokenPairForUser() error = %v", err)
	}

	if _, err := Refresh(desktopContext(http.MethodPost, "https://api.example/v1/auth/refresh", ""), desktop.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("cookie Refresh() with desktop token error = %v, want %v", err, ErrUsedRefreshToken)
	}
	if _, err := RefreshDesktopSession(desktopContext(http.MethodPost, "https://api.example/v1/auth/desktop/refresh", ""), browser.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("RefreshDesktopSession() with browser token error = %v, want %v", err, ErrUsedRefreshToken)
	}

	// A wrong-endpoint attempt is refused, not treated as theft.
	if loadSession(t, desktop.SessionID).IsRevoked || loadSession(t, browser.SessionID).IsRevoked {
		t.Fatal("a session was revoked by a refresh on the wrong endpoint")
	}
}

func TestRequireDesktopAuthRejectsBrowserRequests(t *testing.T) {
	user := setupDesktopTest(t)

	pair, err := CreateDesktopSessionForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/passivelogin", ""), user, "PC")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}

	ctx := desktopContext(http.MethodGet, "https://api.example/v1/auth/desktop/me", pair.IdenityToken)
	ctx.Request.Header.Set("Origin", "https://app.example")
	if _, _, err := RequireDesktopAuth(ctx); err != ErrUnauthorized {
		t.Fatalf("RequireDesktopAuth() with Origin error = %v, want %v", err, ErrUnauthorized)
	}
}

func TestDesktopSessionLogoutAndRevoke(t *testing.T) {
	user := setupDesktopTest(t)

	first, err := CreateDesktopSessionForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/passivelogin", ""), user, "PC")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}
	second, err := CreateDesktopSessionForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/passivelogin", ""), user, "Laptop")
	if err != nil {
		t.Fatalf("CreateDesktopSessionForUser() error = %v", err)
	}

	sessions, listErr := ListDesktopSessions(desktopContext(http.MethodGet, "/", "").Request.Context(), user.ID)
	if listErr != nil || len(sessions) != 2 {
		t.Fatalf("ListDesktopSessions() = %d sessions, %v; want 2", len(sessions), listErr)
	}

	if err := LogoutDesktopSession(desktopContext(http.MethodPost, "https://api.example/v1/auth/desktop/logout", ""), first.RefreshToken); err != nil {
		t.Fatalf("LogoutDesktopSession() error = %v", err)
	}
	if !loadSession(t, first.SessionID).IsRevoked {
		t.Fatal("logout did not revoke the session")
	}

	if err := RevokeDesktopSessionForUser(desktopContext(http.MethodGet, "/", "").Request.Context(), uuid.New(), second.SessionID, ""); err != ErrInvalidSession {
		t.Fatalf("revoking another user's device error = %v, want %v", err, ErrInvalidSession)
	}
	browser, err := CreateTokenPairForUser(desktopContext(http.MethodPost, "https://api.example/v1/auth/login", ""), user)
	if err != nil {
		t.Fatalf("CreateTokenPairForUser() error = %v", err)
	}
	if err := RevokeDesktopSessionForUser(desktopContext(http.MethodGet, "/", "").Request.Context(), user.ID, second.SessionID, ""); err != nil {
		t.Fatalf("RevokeDesktopSessionForUser() error = %v", err)
	}
	if _, _, err := RequireDesktopAuth(desktopContext(http.MethodGet, "https://api.example/v1/auth/desktop/me", second.IdenityToken)); err != ErrUnauthorized {
		t.Fatalf("RequireDesktopAuth() after revoking error = %v, want %v", err, ErrUnauthorized)
	}
	// The revoked app refreshing once more is no theft: the user's other sessions stay.
	if _, err := RefreshDesktopSession(desktopContext(http.MethodPost, "https://api.example/v1/auth/desktop/refresh", ""), second.RefreshToken); err != ErrUsedRefreshToken {
		t.Fatalf("RefreshDesktopSession() after revoking error = %v, want %v", err, ErrUsedRefreshToken)
	}
	if loadSession(t, browser.SessionID).IsRevoked {
		t.Fatal("refreshing a revoked desktop session signed the user out everywhere")
	}

	sessions, _ = ListDesktopSessions(desktopContext(http.MethodGet, "/", "").Request.Context(), user.ID)
	if len(sessions) != 0 {
		t.Fatalf("ListDesktopSessions() after revoking = %d sessions, want 0", len(sessions))
	}
}

func TestPassiveLoginRemembersDesktopClient(t *testing.T) {
	setupDesktopTest(t)

	token, _, err := RequestPassiveLoginTokenForClient(desktopContext(http.MethodGet, "/", "").Request.Context(), "192.0.2.1", PassiveLoginClient{Type: PassiveLoginClientDesktop, DeviceName: "PC"})
	if err != nil {
		t.Fatalf("RequestPassiveLoginTokenForClient() error = %v", err)
	}
	if got := PassiveLoginClientFor(token); got.Type != PassiveLoginClientDesktop || got.DeviceName != "PC" {
		t.Fatalf("PassiveLoginClientFor() = %+v, want desktop PC", got)
	}

	legacy, _, err := RequestPassiveLoginToken(desktopContext(http.MethodGet, "/", "").Request.Context(), "192.0.2.1")
	if err != nil {
		t.Fatalf("RequestPassiveLoginToken() error = %v", err)
	}
	if got := PassiveLoginClientFor(legacy); got.Type != "" {
		t.Fatalf("PassiveLoginClientFor(legacy) = %+v, want empty", got)
	}
}

func TestNormalizeDesktopDeviceName(t *testing.T) {
	long := ""
	for i := 0; i < 100; i++ {
		long += "x"
	}
	tests := map[string]string{
		"  Gaming PC  ":  "Gaming PC",
		"evil\x00\nname": "evilname",
		long:             long[:desktopDeviceNameMaxLength],
	}
	for in, want := range tests {
		if got := NormalizeDesktopDeviceName(in); got != want {
			t.Errorf("NormalizeDesktopDeviceName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRequireOwnCommander(t *testing.T) {
	user := &entities.User{CmdrName: "Iron Ladle", AltCmdrNames: []string{"Zweiter Löffel"}}
	cases := []struct {
		header string
		ok     bool
	}{
		{"", true},
		{"Iron%20Ladle", true},
		{"iron%20ladle", true},
		{"Zweiter%20L%C3%B6ffel", true},
		{"Someone%20Else", false},
		// Not percent-encoded: taken as it is.
		{"Iron Ladle", true},
		{"%zz", false},
	}
	for _, tc := range cases {
		ctx := desktopContext(http.MethodPut, "/carrier/connector/seen", "")
		if tc.header != "" {
			ctx.Request.Header.Set(JournalCommanderHeader, tc.header)
		}
		err := RequireOwnCommander(ctx, user)
		if tc.ok && err != nil {
			t.Fatalf("header %q: refused, want accepted", tc.header)
		}
		if !tc.ok && err != ErrOtherCommander {
			t.Fatalf("header %q: got %v, want ErrOtherCommander", tc.header, err)
		}
	}
}

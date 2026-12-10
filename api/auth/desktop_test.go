package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db/entities"

	"github.com/gin-gonic/gin"
)

// setupSessions gives a test the auth tables, Redis, one user and the session manager.
func setupSessions(t *testing.T) *entities.User {
	t.Helper()
	user := authtest.Setup(t)
	if err := auth.InitializeSessions(nil); err != nil {
		t.Fatal(err)
	}
	return user
}

// approvedDesktopPassiveLogin runs the first two steps of linking: the app asks for a token
// and the user approves it (the approval is written straight into Redis here).
func approvedDesktopPassiveLogin(t *testing.T, userID string) (string, string) {
	t.Helper()
	token, sessionID, err := auth.RequestPassiveLoginTokenForClient(t.Context(), "192.0.2.5", auth.PassiveLoginClient{Type: auth.PassiveLoginClientDesktop, DeviceName: "Gaming PC"})
	if err != nil {
		t.Fatalf("RequestPassiveLoginTokenForClient() error = %v", err)
	}
	if err := cache.Redis.Set(t.Context(), "state:passive_login_verified:"+token, `"`+userID+`"`, 0).Err(); err != nil {
		t.Fatalf("failed to approve token: %v", err)
	}
	return token, sessionID
}

func TestCompletePassiveLoginIssuesDesktopSessionInBody(t *testing.T) {
	user := setupSessions(t)
	token, sessionID := approvedDesktopPassiveLogin(t, user.ID.String())

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/passivelogin", strings.NewReader(`{"token":"`+token+`","sessionId":"`+sessionID+`"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("User-Agent", "RuehrstaatDesktop/test")

	completePassiveLogin(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("desktop completion set cookies %v, want none", cookies)
	}
	var body desktopTokenResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}
	if body.Token == "" || body.RefreshToken == "" || body.ExpiresAt == 0 {
		t.Fatalf("response = %+v, want access token, refresh token and expiry", body)
	}

	// The new credential works for the desktop endpoints.
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "https://api.example/v1/auth/desktop/me", nil)
	c.Request.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	c.Request.Header.Set("Authorization", "Bearer "+body.Token)
	getDesktopUser(c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deviceName":"Gaming PC"`) {
		t.Fatalf("desktop/me = %d %s, want 200 with the device name", w.Code, w.Body.String())
	}
}

func TestCompletePassiveLoginRefusesDesktopSessionForBrowsers(t *testing.T) {
	user := setupSessions(t)
	token, sessionID := approvedDesktopPassiveLogin(t, user.ID.String())

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/passivelogin", strings.NewReader(`{"token":"`+token+`","sessionId":"`+sessionID+`"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Origin", "https://app.example")
	c.Request.Header.Set("Sec-Fetch-Site", "same-site")

	completePassiveLogin(c)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body %s)", w.Code, w.Body.String())
	}
	// The pending login is untouched, so the real app can still finish it.
	if !cache.HasState("passive_login_verified", token) {
		t.Fatal("a refused browser completion consumed the approval")
	}
}

func TestDesktopEndpointsRefuseBrowserRequests(t *testing.T) {
	setupSessions(t)

	for name, handler := range map[string]gin.HandlerFunc{"refresh": refreshDesktopSession, "logout": logoutDesktopSession} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/desktop/"+name, strings.NewReader(`{"refreshToken":"x"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Origin", "https://app.example")
		handler(c)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s from a browser: status = %d, want 403", name, w.Code)
		}
	}
}

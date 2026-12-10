package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/auth/nox"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"

	miniredis "github.com/alicebob/miniredis/v2"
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

// setupDeviceLogins wires quick and passive login the way main.go does.
func setupDeviceLogins(t *testing.T) (*entities.User, *miniredis.Miniredis) {
	t.Helper()
	user, server := setupCredentials(t)
	if err := auth.InitializeDeviceLogins(nox.NewStateStore(cache.Redis), nil); err != nil {
		t.Fatal(err)
	}
	return user, server
}

// websiteSession signs user in on the website signedInAgo ago and returns the refresh cookie and
// the session.
func websiteSession(t *testing.T, user *entities.User, signedInAgo time.Duration) (*http.Cookie, entities.RefreshToken) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login", nil)
	pair, err := auth.CreateTokenPairForUser(c, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Exec("UPDATE refresh_tokens SET auth_time = ? WHERE id = ?", time.Now().Add(-signedInAgo).Truncate(time.Second), pair.SessionID).Error; err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: "refresh_token", Value: pair.RefreshToken}, sessionRow(t, "id = ?", pair.SessionID)
}

func sessionRow(t *testing.T, where string, args ...any) entities.RefreshToken {
	t.Helper()
	var session entities.RefreshToken
	if err := db.DB.Where(where, args...).First(&session).Error; err != nil {
		t.Fatal(err)
	}
	return session
}

// desktopApp sends a request the way the desktop app's API client does.
func desktopApp(r *http.Request) {
	r.Header.Set("User-Agent", "RuehrstaatDesktop/test")
	r.Header.Set("Accept", "application/json")
}

// website sends a request from the website, signed in with cookie unless it is nil.
func website(cookie *http.Cookie) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("Origin", "https://app.example")
		if cookie != nil {
			r.AddCookie(cookie)
		}
	}
}

func deviceCall(handler gin.HandlerFunc, method, path, body string, client func(*http.Request)) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, "https://api.example/v1/auth/"+path, strings.NewReader(body))
	if body != "" {
		c.Request.Header.Set("Content-Type", "application/json")
	}
	client(c.Request)
	handler(c)
	return w
}

// startDeviceLogin starts a quick or passive login and returns the body to approve it with and
// the body to poll with.
func startDeviceLogin(t *testing.T, handler gin.HandlerFunc, path string, client func(*http.Request)) (string, string) {
	t.Helper()
	w := deviceCall(handler, http.MethodGet, path, "", client)
	var start struct {
		Token     string `json:"token"`
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &start); err != nil || w.Code != http.StatusOK || start.Token == "" || start.SessionID == "" {
		t.Fatalf("start = %d %s, want a token and a session id", w.Code, w.Body.String())
	}
	approve, _ := json.Marshal(map[string]string{"token": start.Token})
	poll, _ := json.Marshal(map[string]string{"token": start.Token, "sessionId": start.SessionID})
	return string(approve), string(poll)
}

func TestPassiveLoginLinksDesktopApp(t *testing.T) {
	user, _ := setupDeviceLogins(t)

	// Only the app itself may ask for a desktop session.
	expectAPIError(t, deviceCall(requestPassiveLoginToken, http.MethodGet, "passivelogin?client=desktop&device=PC", "", website(nil)), http.StatusForbidden, "A4006")

	approve, poll := startDeviceLogin(t, requestPassiveLoginToken, "passivelogin?client=desktop&device="+url.QueryEscape("  Gaming PC\n"), desktopApp)

	// The app waits for the approval on A5015 (ruehrstaatDesktop internal/api/client.go).
	expectAPIError(t, deviceCall(completePassiveLogin, http.MethodPost, "passivelogin", poll, desktopApp), http.StatusBadRequest, "A5015")

	stale, _ := websiteSession(t, user, time.Hour)
	expectAPIError(t, deviceCall(verifyPassiveLoginToken, http.MethodPut, "passivelogin", approve, website(stale)), http.StatusPreconditionRequired, "A2014")
	fresh, approver := websiteSession(t, user, 10*time.Minute)
	if w := deviceCall(verifyPassiveLoginToken, http.MethodPut, "passivelogin", approve, website(fresh)); w.Code != http.StatusOK {
		t.Fatalf("approval = %d %s, want 200", w.Code, w.Body.String())
	}

	// A browser cannot collect the app's session, and trying does not use up the approval.
	expectAPIError(t, deviceCall(completePassiveLogin, http.MethodPost, "passivelogin", poll, website(nil)), http.StatusBadRequest, "A5014")

	w := deviceCall(completePassiveLogin, http.MethodPost, "passivelogin", poll, desktopApp)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 0 {
		t.Fatalf("completion = %d %s, cookies %v; want 200 without cookies", w.Code, w.Body.String(), w.Result().Cookies())
	}
	var tokens desktopTokenResponse
	if err := json.Unmarshal(w.Body.Bytes(), &tokens); err != nil || tokens.Token == "" || tokens.RefreshToken == "" || tokens.ExpiresAt == 0 {
		t.Fatalf("completion body = %s, want token, expiresAt and refreshToken", w.Body.String())
	}
	expectAPIError(t, deviceCall(completePassiveLogin, http.MethodPost, "passivelogin", poll, desktopApp), http.StatusBadRequest, "A5014")

	session := sessionRow(t, "session_type = ?", entities.SessionTypeDesktop)
	if session.DeviceName == nil || *session.DeviceName != "Gaming PC" || !session.AuthTime.Equal(approver.AuthTime) {
		t.Fatalf("desktop session = name %v, auth time %v; want Gaming PC and the approver's %v", session.DeviceName, session.AuthTime, approver.AuthTime)
	}
	if lifetime := session.ExpiresAt.Sub(*session.LastUsedAt); lifetime != auth.DesktopSessionTTL {
		t.Fatalf("desktop session lasts %v, want %v", lifetime, auth.DesktopSessionTTL)
	}

	w = deviceCall(getDesktopUser, http.MethodGet, "desktop/me", "", func(r *http.Request) {
		desktopApp(r)
		r.Header.Set("Authorization", "Bearer "+tokens.Token)
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deviceName":"Gaming PC"`) {
		t.Fatalf("desktop/me = %d %s, want 200 with the device name", w.Code, w.Body.String())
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

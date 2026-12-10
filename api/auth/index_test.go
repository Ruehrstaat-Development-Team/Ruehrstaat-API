package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authpkg "ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/auth/nox"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/util"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/google/uuid"
	jsoniter "github.com/json-iterator/go"
	"github.com/lib/pq"
	"github.com/pquerna/otp/totp"
	"github.com/redis/go-redis/v9"
	noxauth "github.com/sevenitynet/octanox/auth"
	noxwebauthn "github.com/sevenitynet/octanox/auth/webauthn"
	"golang.org/x/crypto/bcrypt"
)

func TestAuthCookieHandlersReturnInvalidTokenWhenRefreshCookieMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	tests := []struct {
		name    string
		handler func(*gin.Context)
	}{
		{name: "refresh", handler: refreshToken},
		{name: "logout", handler: logout},
		{name: "logout all", handler: logoutAll},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", nil)
			c.Request.Header.Set("Origin", "https://app.example")

			tt.handler(c)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusUnauthorized)
			}

			var body struct {
				Code string `json:"code"`
				Name string `json:"name"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("failed to decode body: %v", err)
			}
			if body.Code != "A1001" {
				t.Fatalf("code = %q, want %q", body.Code, "A1001")
			}
			if body.Name != "A1001" {
				t.Fatalf("name = %q, want %q", body.Name, "A1001")
			}

			cookie := w.Header().Get("Set-Cookie")
			if tt.name == "refresh" {
				if cookie != "" {
					t.Fatalf("Set-Cookie = %q, want empty", cookie)
				}
				return
			}

			if !strings.Contains(cookie, "refresh_token=") || !strings.Contains(cookie, "Max-Age=0") {
				t.Fatalf("Set-Cookie = %q, want cleared refresh cookie", cookie)
			}
		})
	}
}

func TestLogoutHandlersClearRefreshCookieOnInvalidRefreshToken(t *testing.T) {
	setupSessions(t)
	refreshToken := strings.Repeat("ab", 32)

	tests := []struct {
		name    string
		handler func(*gin.Context)
	}{
		{name: "logout", handler: logout},
		{name: "logout all", handler: logoutAll},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", nil)
			c.Request.Header.Set("Origin", "https://app.example")
			c.Request.AddCookie(&http.Cookie{Name: "refresh_token", Value: refreshToken})

			tt.handler(c)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusUnauthorized)
			}

			cookie := w.Header().Get("Set-Cookie")
			if !strings.Contains(cookie, "refresh_token=") || !strings.Contains(cookie, "Max-Age=0") {
				t.Fatalf("Set-Cookie = %q, want cleared refresh cookie", cookie)
			}
		})
	}
}

func TestSessionEstablishingHandlersRejectCrossSiteRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("REFRESH_COOKIE_SAMESITE", "none")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	tests := []struct {
		name    string
		handler func(*gin.Context)
	}{
		{name: "quicklogin completion", handler: completeQuickLogin},
		{name: "passivelogin completion", handler: completePassiveLogin},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", nil)
			c.Request.Header.Set("Sec-Fetch-Site", "cross-site")

			tt.handler(c)

			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusForbidden)
			}

			var body struct {
				Code string `json:"code"`
				Name string `json:"name"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("failed to decode body: %v", err)
			}
			if body.Code != "A4000" {
				t.Fatalf("code = %q, want %q", body.Code, "A4000")
			}
			if body.Name != "A4000" {
				t.Fatalf("name = %q, want %q", body.Name, "A4000")
			}
		})
	}
}

func TestAuthCookieIssuingHandlersAllowConfiguredOriginBeforeDTOValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("REFRESH_COOKIE_SAMESITE", "none")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	tests := []struct {
		name    string
		handler func(*gin.Context)
	}{
		{name: "login", handler: login},
		{name: "login totp", handler: loginTotp},
		{name: "fido2 end", handler: endLoginFido2},
		{name: "quicklogin completion", handler: completeQuickLogin},
		{name: "passivelogin completion", handler: completePassiveLogin},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", nil)
			c.Request.Header.Set("Origin", "https://app.example")

			tt.handler(c)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
			}
		})
	}
}

func TestAuthCookieIssuingHandlersRejectBrowserRequestsWithoutTrustedOriginMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("REFRESH_COOKIE_SAMESITE", "none")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	tests := []struct {
		name    string
		handler func(*gin.Context)
		body    string
	}{
		{name: "login", handler: login, body: `{"email":"user@example.com","password":"secret"}`},
		{name: "login totp", handler: loginTotp, body: `{"state":"state-123","code":"123456"}`},
		{name: "fido2 end", handler: endLoginFido2, body: `{}`},
		{name: "quicklogin completion", handler: completeQuickLogin, body: `{"token":"123456","sessionId":"abc"}`},
		{name: "passivelogin completion", handler: completePassiveLogin, body: `{"token":"123456","sessionId":"abc"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", strings.NewReader(tt.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("User-Agent", "Mozilla/5.0")
			c.Request.Header.Set("Accept", "application/json")

			tt.handler(c)

			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, http.StatusForbidden, w.Body.String())
			}
		})
	}
}

func TestAuthCookieIssuingHandlersAllowNonBrowserRequestsWithoutOriginMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("REFRESH_COOKIE_SAMESITE", "none")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	tests := []struct {
		name    string
		handler func(*gin.Context)
	}{
		{name: "login", handler: login},
		{name: "login totp", handler: loginTotp},
		{name: "fido2 end", handler: endLoginFido2},
		{name: "quicklogin completion", handler: completeQuickLogin},
		{name: "passivelogin completion", handler: completePassiveLogin},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", nil)
			c.Request.Header.Set("User-Agent", "Go-http-client/1.1")
			c.Request.Header.Set("Accept", "application/json")

			tt.handler(c)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, http.StatusBadRequest, w.Body.String())
			}
		})
	}
}

func TestAuthCookieIssuingHandlersRejectCrossSiteRequestsUnderLaxCookies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("REFRESH_COOKIE_SAMESITE", "lax")
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")

	tests := []struct {
		name    string
		handler func(*gin.Context)
	}{
		{name: "login", handler: login},
		{name: "login totp", handler: loginTotp},
		{name: "fido2 end", handler: endLoginFido2},
		{name: "quicklogin completion", handler: completeQuickLogin},
		{name: "passivelogin completion", handler: completePassiveLogin},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth", nil)
			c.Request.Header.Set("Sec-Fetch-Site", "cross-site")

			tt.handler(c)

			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusForbidden)
			}
		})
	}
}

func TestSetRefreshTokenCookieUsesConfiguredSameSite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name    string
		env     string
		request *http.Request
		want    string
	}{
		{name: "default lax", env: "", request: httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil), want: "SameSite=Lax"},
		{name: "strict", env: "strict", request: httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil), want: "SameSite=Strict"},
		{name: "none on secure request", env: "none", request: httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login", nil), want: "SameSite=None"},
		{name: "none falls back to lax on insecure request", env: "none", request: httptest.NewRequest(http.MethodPost, "http://api.example/v1/auth/login", nil), want: "SameSite=Lax"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("REFRESH_COOKIE_SAMESITE", tt.env)

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = tt.request

			setRefreshTokenCookie(c, "secret", 60)

			cookie := w.Header().Get("Set-Cookie")
			if !strings.Contains(cookie, tt.want) {
				t.Fatalf("Set-Cookie = %q, want substring %q", cookie, tt.want)
			}
		})
	}
}

func TestWriteSessionTokenResponseUsesStandardContract(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)

	writeSessionTokenResponse(c, &authpkg.TokenPair{
		RefreshToken: "refresh-secret",
		IdenityToken: "identity-token",
		ExpiresAt:    1234567890,
		SessionID:    uuid.New(),
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode body: %v", err)
	}
	if body["token"] != "identity-token" {
		t.Fatalf("token = %v, want %q", body["token"], "identity-token")
	}
	if body["expiresAt"] != float64(1234567890) {
		t.Fatalf("expiresAt = %v, want %v", body["expiresAt"], float64(1234567890))
	}
	if _, exists := body["sessionId"]; exists {
		t.Fatal("sessionId should not be exposed in response body")
	}
	if _, exists := body["refreshToken"]; exists {
		t.Fatal("refreshToken should not be exposed in response body")
	}
	if cookie := w.Header().Get("Set-Cookie"); !strings.Contains(cookie, "refresh_token=refresh-secret") {
		t.Fatalf("Set-Cookie = %q, want refresh token cookie", cookie)
	}
}

func TestDiscordLoginCallbackRedirectsBrowserFailuresToFrontend(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_URL", "https://frontend.ruehrstaat.org/app")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/auth/discord/callback", nil)
	c.Request.Header.Set("Accept", "text/html,application/xhtml+xml")

	discordLoginCallback(c)

	if w.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusTemporaryRedirect)
	}
	location := w.Header().Get("Location")
	if location != "https://frontend.ruehrstaat.org/app/auth/callbacks/discord?success=false" {
		t.Fatalf("Location = %q, want %q", location, "https://frontend.ruehrstaat.org/app/auth/callbacks/discord?success=false")
	}
}

func TestDiscordLoginCallbackUsesLocaleAwareFallbackOnMissingState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_URL", "https://frontend.ruehrstaat.org/app")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/auth/discord/callback", nil)
	c.Request.Header.Set("Accept", "text/html,application/xhtml+xml")
	c.Request.Header.Set("Referer", "https://frontend.ruehrstaat.org/app/de/login")

	discordLoginCallback(c)

	if w.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusTemporaryRedirect)
	}
	location := w.Header().Get("Location")
	if location != "https://frontend.ruehrstaat.org/app/de/auth/callbacks/discord?success=false" {
		t.Fatalf("Location = %q, want %q", location, "https://frontend.ruehrstaat.org/app/de/auth/callbacks/discord?success=false")
	}
}

func setupAuthHandlerTestRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()

	server := miniredis.RunT(t)
	previous := cache.Redis
	cache.Redis = redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		_ = cache.Redis.Close()
		cache.Redis = previous
	})
	return server
}

const (
	testOTPKey    = "abcdefghijklmnopqrstuvwxyz012345"
	testTOTP      = "JBSWY3DPEHPK3PXP"
	testEmail     = "cmdr@example.com"
	testPassword  = "Str0ng!Password"
	legacyBackup  = "Xk3-9fQz"
	legacySecret  = "enc:r7nC62dzP7p9XPDQbNwiWMwWr/oH54tANUKJOy/bW1go5SwyQtGS8U/syi4=" // testTOTP, by the removed auth.OtpEncryptString
	legacyCodeEnc = "enc:0p++LnX2cSnEalRJNyA07suqD+6iBcdkJuStZs0uqmUJiL4L"             // legacyBackup, likewise
)

// setupCredentials wires password login and TOTP the way main.go does, for the session user,
// who signs in with testEmail and testPassword stored as a bcrypt hash from before Argon2id.
func setupCredentials(t *testing.T) (*entities.User, *miniredis.Miniredis) {
	t.Helper()
	user := setupSessions(t)
	server := setupAuthHandlerTestRedis(t)
	t.Setenv("OTP_ENC_KEY", testOTPKey)
	t.Setenv("OTP_ENC_KEY_V2", "")
	secrets, err := nox.NewOTPSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	if err := authpkg.InitializeCredentials(secrets, nox.NewRedisRateLimiter(cache.Redis), nox.NewRedisReplayGuard(cache.Redis), nox.NewStateStore(cache.Redis), nil); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), authpkg.BcryptCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Exec("UPDATE users SET email = ?, password = ? WHERE id = ?", testEmail, string(hash), user.ID).Error; err != nil {
		t.Fatal(err)
	}
	return user, server
}

// enableLegacyTOTP gives the user TOTP as enrolled before octanox: an "enc:" secret and an
// "enc:" backup code.
func enableLegacyTOTP(t *testing.T, user *entities.User) {
	t.Helper()
	if err := db.DB.Exec("UPDATE users SET otp_active = true, otp_verified = true, otp_secret = ?, otp_backup_codes = ? WHERE id = ?", legacySecret, pq.StringArray{legacyCodeEnc}, user.ID).Error; err != nil {
		t.Fatal(err)
	}
}

func postAuth(handler gin.HandlerFunc, body string, clientIP string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Origin", "https://app.example")
	c.Request.RemoteAddr = clientIP + ":4711"
	handler(c)
	return w
}

func loginBodyJSON(email string, password string) string {
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	return string(body)
}

func totpBodyJSON(state string, code string) string {
	body, _ := json.Marshal(map[string]string{"state": state, "code": code})
	return string(body)
}

// expectAPIError checks the status and code of an error answer and returns its state.
func expectAPIError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) string {
	t.Helper()
	var body struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != status || body.Code != code {
		t.Fatalf("answer = %d %s, want %d %s", w.Code, w.Body.String(), status, code)
	}
	return body.State
}

func expectSignedIn(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Set-Cookie"), "refresh_token=") {
		t.Fatalf("answer = %d %s, want a session", w.Code, w.Body.String())
	}
}

func currentTOTP(t *testing.T) string {
	t.Helper()
	code, err := totp.GenerateCode(testTOTP, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestPasswordLoginWithTOTP(t *testing.T) {
	user, _ := setupCredentials(t)
	enableLegacyTOTP(t, user)
	const ip = "198.51.100.7"

	// The password alone yields no session, only the state for the second step.
	w := postAuth(login, loginBodyJSON(testEmail, testPassword), ip)
	state := expectAPIError(t, w, http.StatusPreconditionRequired, "A2003")
	if state == "" || strings.Contains(w.Header().Get("Set-Cookie"), "refresh_token=") {
		t.Fatalf("login of a TOTP account = %s, Set-Cookie %q; want a state and no session", w.Body.String(), w.Header().Get("Set-Cookie"))
	}
	var stored string
	db.DB.Raw("SELECT password FROM users WHERE id = ?", user.ID).Scan(&stored)
	if !strings.HasPrefix(stored, "$argon2id$") {
		t.Fatalf("password hash after login = %q, want it upgraded to Argon2id", stored)
	}

	// A wrong or malformed code keeps the login waiting under the same state.
	code := currentTOTP(t)
	wrong := fmt.Sprintf("%06d", (mustAtoi(t, code)+1)%1000000)
	for _, attempt := range []string{wrong, "abc"} {
		if got := expectAPIError(t, postAuth(loginTotp, totpBodyJSON(state, attempt), ip), http.StatusForbidden, "A4003"); got != state {
			t.Fatalf("state after code %q = %q, want %q", attempt, got, state)
		}
	}
	expectSignedIn(t, postAuth(loginTotp, totpBodyJSON(state, code), ip))
	expectAPIError(t, postAuth(loginTotp, totpBodyJSON(state, code), ip), http.StatusBadRequest, "A1007")

	// The same code does not sign in twice; a backup code stored before octanox does, once.
	state = expectAPIError(t, postAuth(login, loginBodyJSON(testEmail, testPassword), ip), http.StatusPreconditionRequired, "A2003")
	expectAPIError(t, postAuth(loginTotp, totpBodyJSON(state, code), ip), http.StatusForbidden, "A4003")
	expectSignedIn(t, postAuth(loginTotp, totpBodyJSON(state, legacyBackup), ip))
	var remaining string
	db.DB.Raw("SELECT otp_backup_codes FROM users WHERE id = ?", user.ID).Scan(&remaining)
	if remaining != "{}" {
		t.Fatalf("backup codes after use = %q, want none", remaining)
	}
}

func TestPasswordLoginRateLimits(t *testing.T) {
	t.Run("an account blocks after five attempts, for exactly the block", func(t *testing.T) {
		_, server := setupCredentials(t)
		for range 5 {
			expectAPIError(t, postAuth(login, loginBodyJSON(testEmail, "Wr0ng!Password"), "198.51.100.1"), http.StatusNotFound, "A4005")
		}
		// From elsewhere and with the right password: the account stays blocked.
		w := postAuth(login, loginBodyJSON(" CMDR@example.com", testPassword), "198.51.100.2")
		expectAPIError(t, w, http.StatusTooManyRequests, "A9004")
		if got := w.Header().Get("Retry-After"); got != "1800" {
			t.Fatalf("Retry-After = %q, want 1800", got)
		}
		server.FastForward(30*time.Minute + time.Second)
		expectSignedIn(t, postAuth(login, loginBodyJSON(testEmail, testPassword), "198.51.100.2"))
	})

	t.Run("concurrent attempts are counted atomically", func(t *testing.T) {
		setupCredentials(t)
		var checked, limited atomic.Int32
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				switch postAuth(login, loginBodyJSON("ghost@example.com", testPassword), "198.51.100.3").Code {
				case http.StatusNotFound:
					checked.Add(1)
				case http.StatusTooManyRequests:
					limited.Add(1)
				}
			})
		}
		wg.Wait()
		if checked.Load() != 5 || limited.Load() != 15 {
			t.Fatalf("checked %d and limited %d of 20 attempts, want 5 and 15", checked.Load(), limited.Load())
		}
	})

	t.Run("TOTP codes have a per-account budget across logins", func(t *testing.T) {
		user, _ := setupCredentials(t)
		enableLegacyTOTP(t, user)
		code := currentTOTP(t)
		wrong := fmt.Sprintf("%06d", (mustAtoi(t, code)+1)%1000000)

		state := expectAPIError(t, postAuth(login, loginBodyJSON(testEmail, testPassword), "198.51.100.4"), http.StatusPreconditionRequired, "A2003")
		for range 4 {
			expectAPIError(t, postAuth(loginTotp, totpBodyJSON(state, wrong), "198.51.100.4"), http.StatusForbidden, "A4003")
		}
		// The fifth wrong code ends this login, and says it is over at the latest when it expires.
		w := postAuth(loginTotp, totpBodyJSON(state, wrong), "198.51.100.4")
		expectAPIError(t, w, http.StatusTooManyRequests, "A2013")
		if after, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || after < 1 || after > 300 {
			t.Fatalf("Retry-After = %q, want the pending login's remaining 5 minutes at most", w.Header().Get("Retry-After"))
		}
		expectAPIError(t, postAuth(loginTotp, totpBodyJSON(state, code), "198.51.100.4"), http.StatusBadRequest, "A1007")

		// A new login from another address gets no new budget: even the right code waits.
		state = expectAPIError(t, postAuth(login, loginBodyJSON(testEmail, testPassword), "203.0.113.9"), http.StatusPreconditionRequired, "A2003")
		w = postAuth(loginTotp, totpBodyJSON(state, code), "203.0.113.9")
		expectAPIError(t, w, http.StatusTooManyRequests, "A2013")
		if got := w.Header().Get("Retry-After"); got != "900" {
			t.Fatalf("Retry-After = %q, want 900", got)
		}
	})
}

func TestPasswordLoginAgainstBcryptHashes(t *testing.T) {
	setupCredentials(t)
	const ip = "198.51.100.5"

	// bcrypt reads only 72 bytes; a longer password is wrong, not a server error.
	expectAPIError(t, postAuth(login, loginBodyJSON(testEmail, testPassword+strings.Repeat("x", 72)), ip), http.StatusNotFound, "A4005")
}

func TestPendingTOTPLoginEndsWithPasswordChange(t *testing.T) {
	user, _ := setupCredentials(t)
	enableLegacyTOTP(t, user)
	const ip = "198.51.100.8"

	state := expectAPIError(t, postAuth(login, loginBodyJSON(testEmail, testPassword), ip), http.StatusPreconditionRequired, "A2003")
	// The password is reset while the login waits for its code.
	if err := db.DB.Exec("UPDATE users SET password = ? WHERE id = ?", bcryptHash(t, "N3w!Password"), user.ID).Error; err != nil {
		t.Fatal(err)
	}
	expectAPIError(t, postAuth(loginTotp, totpBodyJSON(state, currentTOTP(t)), ip), http.StatusBadRequest, "A1007")
}

// Credential changes check the password and the second factor on a snapshot of the user, then
// write under the user's row lock; a change of either in between must stop them.
func TestCredentialChangesRecheckUnderLock(t *testing.T) {
	changeContext := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/users/@me", nil)
		return c
	}
	snapshot := func(t *testing.T, id uuid.UUID) *entities.User {
		t.Helper()
		user := &entities.User{}
		if err := db.DB.Where("id = ?", id).First(user).Error; err != nil {
			t.Fatal(err)
		}
		return user
	}

	t.Run("password change after TOTP was turned on", func(t *testing.T) {
		user, _ := setupCredentials(t)
		checked := snapshot(t, user.ID)
		enableLegacyTOTP(t, user)

		if err := authpkg.ChangePassword(changeContext(), checked, testPassword, "N3w!Password", nil); err != authpkg.ErrUserOtpMissing {
			t.Fatalf("ChangePassword() error = %v, want %v", err, authpkg.ErrUserOtpMissing)
		}
		if snapshot(t, user.ID).Password != checked.Password {
			t.Fatal("ChangePassword() changed the password without a TOTP code")
		}
	})

	t.Run("email change after the password changed", func(t *testing.T) {
		user, _ := setupCredentials(t)
		checked := snapshot(t, user.ID)
		if err := db.DB.Exec("UPDATE users SET password = ? WHERE id = ?", bcryptHash(t, "N3w!Password"), user.ID).Error; err != nil {
			t.Fatal(err)
		}

		if err := authpkg.InitiateEmailChange(changeContext(), checked, "new@example.org", testPassword, nil); err != authpkg.ErrInvalidCredentials {
			t.Fatalf("InitiateEmailChange() with the replaced password error = %v, want %v", err, authpkg.ErrInvalidCredentials)
		}
	})
}

func bcryptHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

const discordUserJSON = `{"id":"80351110224678912","username":"cmdr","discriminator":"1234"}`

// setupDiscordLogin wires Discord login the way main.go does, for the session user, whose
// account is linked to discordUserJSON.
func setupDiscordLogin(t *testing.T) *entities.User {
	t.Helper()
	user, _ := setupCredentials(t)
	if err := authpkg.InitializeDiscord(nox.NewStateStore(cache.Redis)); err != nil {
		t.Fatal(err)
	}
	authtest.StubDiscord(t, discordUserJSON)
	if err := db.DB.Exec("UPDATE users SET discord_id = ? WHERE id = ?", "80351110224678912", user.ID).Error; err != nil {
		t.Fatal(err)
	}
	return user
}

// beginDiscordLoginFlow starts a login and returns the state Discord sends back with and the
// cookie that binds it to the browser.
func beginDiscordLoginFlow(t *testing.T) (string, *http.Cookie) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "https://api.example/v1/auth/login/discord?redirect_to="+url.QueryEscape("https://app.example/de/auth/callbacks/discord"), nil)
	beginDiscordLogin(c)
	var body struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.URL == "" {
		t.Fatalf("begin = %d %s, want an authorize URL", w.Code, w.Body.String())
	}
	authorize, err := url.Parse(body.URL)
	if err != nil || authorize.Host != "discord.com" || authorize.Query().Get("redirect_uri") != "https://api.example/v1/auth/discord/callback" {
		t.Fatalf("authorize URL = %q, want Discord with the login callback", body.URL)
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Value == authorize.Query().Get("state") {
			return cookie.Value, cookie
		}
	}
	t.Fatalf("begin set no cookie for the state, Set-Cookie %q", w.Header().Values("Set-Cookie"))
	return "", nil
}

func discordLoginCallbackWith(state string, cookie *http.Cookie) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "https://api.example/v1/auth/discord/callback?code=oauth-code&state="+state, nil)
	c.Request.Header.Set("Accept", "text/html")
	c.Request.AddCookie(cookie)
	discordLoginCallback(c)
	return w
}

func responseCookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func TestDiscordLogin(t *testing.T) {
	const back = "https://app.example/de/auth/callbacks/discord"

	t.Run("an account without TOTP gets a session", func(t *testing.T) {
		setupDiscordLogin(t)
		state, cookie := beginDiscordLoginFlow(t)
		w := discordLoginCallbackWith(state, cookie)
		if got := w.Header().Get("Location"); got != back+"?success=true" || responseCookie(w, "refresh_token") == nil {
			t.Fatalf("callback = %d to %q, want a session and %q", w.Code, got, back+"?success=true")
		}
	})

	t.Run("an account with TOTP gets no session until the code from the cookie's step", func(t *testing.T) {
		user := setupDiscordLogin(t)
		enableLegacyTOTP(t, user)
		state, cookie := beginDiscordLoginFlow(t)
		w := discordLoginCallbackWith(state, cookie)
		mfa := responseCookie(w, discordMFACookieName)
		if got := w.Header().Get("Location"); got != back+"?success=mfa" || responseCookie(w, "refresh_token") != nil {
			t.Fatalf("callback = %d to %q, Set-Cookie %q; want no session and %q", w.Code, got, w.Header().Values("Set-Cookie"), back+"?success=mfa")
		}
		if mfa == nil || mfa.Value == "" || mfa.Path != "/v1/auth/login/totp" || !mfa.HttpOnly || !mfa.Secure || mfa.SameSite != http.SameSiteLaxMode || strings.Contains(w.Header().Get("Location"), mfa.Value) {
			t.Fatalf("MFA cookie = %+v, want an HttpOnly, Secure, Lax cookie for the TOTP endpoint only", mfa)
		}

		totpWithCookie := func(code string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login/totp", strings.NewReader(`{"code":"`+code+`"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("Origin", "https://app.example")
			c.Request.AddCookie(mfa)
			loginTotp(c)
			return w
		}
		code := currentTOTP(t)
		wrong := fmt.Sprintf("%06d", (mustAtoi(t, code)+1)%1000000)
		if got := expectAPIError(t, totpWithCookie(wrong), http.StatusForbidden, "A4003"); got != "" {
			t.Fatalf("state after a wrong code = %q, want the cookie's state kept out of the body", got)
		}
		w = totpWithCookie(code)
		if cleared := responseCookie(w, discordMFACookieName); w.Code != http.StatusOK || responseCookie(w, "refresh_token") == nil || cleared == nil || cleared.MaxAge >= 0 {
			t.Fatalf("answer = %d %s, Set-Cookie %q; want a session and the MFA cookie cleared", w.Code, w.Body.String(), w.Header().Values("Set-Cookie"))
		}
	})

	t.Run("a callback without the browser's state cookie is refused and keeps the state", func(t *testing.T) {
		setupDiscordLogin(t)
		state, cookie := beginDiscordLoginFlow(t)
		w := discordLoginCallbackWith(state, &http.Cookie{Name: cookie.Name, Value: strings.Repeat("0", len(state))})
		if got := w.Header().Get("Location"); got != "https://app.example/auth/callbacks/discord?success=false" || responseCookie(w, "refresh_token") != nil {
			t.Fatalf("callback = %d to %q, want no session", w.Code, got)
		}
		if got := discordLoginCallbackWith(state, cookie).Header().Get("Location"); got != back+"?success=true" {
			t.Fatalf("callback from the right browser afterwards went to %q, want %q", got, back+"?success=true")
		}
	})
}

func TestQuickLogin(t *testing.T) {
	user, server := setupDeviceLogins(t)
	device := website(nil)

	approve, poll := startDeviceLogin(t, requestQuickLoginToken, "quicklogin", device)
	var code struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(approve), &code)
	if !regexp.MustCompile(`^[A-Z2-9]{4}-[A-Z2-9]{4}$`).MatchString(code.Token) {
		t.Fatalf("user code = %q, want XXXX-XXXX", code.Token)
	}

	// Approving needs a sign-in within the last 15 minutes, and a code approves once.
	stale, _ := websiteSession(t, user, time.Hour)
	expectAPIError(t, deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", approve, website(stale)), http.StatusPreconditionRequired, "A2014")
	expectAPIError(t, deviceCall(completeQuickLogin, http.MethodPost, "quicklogin", poll, device), http.StatusBadRequest, "A5004")
	fresh, approver := websiteSession(t, user, 10*time.Minute)
	if w := deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", approve, website(fresh)); w.Code != http.StatusOK {
		t.Fatalf("approval = %d %s, want 200", w.Code, w.Body.String())
	}
	expectAPIError(t, deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", approve, website(fresh)), http.StatusBadRequest, "A1001")

	// The new device's session counts as signed in when the approver signed in.
	w := deviceCall(completeQuickLogin, http.MethodPost, "quicklogin", poll, device)
	expectSignedIn(t, w)
	session := sessionRow(t, "token_hash = ?", util.HashToken(responseCookie(w, "refresh_token").Value))
	if session.SessionType != entities.SessionTypeBrowser || !session.AuthTime.Equal(approver.AuthTime) {
		t.Fatalf("quick login session = %s signed in %v, want browser signed in %v", session.SessionType, session.AuthTime, approver.AuthTime)
	}
	expectAPIError(t, deviceCall(completeQuickLogin, http.MethodPost, "quicklogin", poll, device), http.StatusBadRequest, "A5004")

	// Codes expire five minutes after the start, approved or not.
	approve, poll = startDeviceLogin(t, requestQuickLoginToken, "quicklogin", device)
	approved, approvedPoll := startDeviceLogin(t, requestQuickLoginToken, "quicklogin", device)
	if w := deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", approved, website(fresh)); w.Code != http.StatusOK {
		t.Fatalf("approval = %d %s, want 200", w.Code, w.Body.String())
	}
	server.FastForward(5*time.Minute + time.Second)
	expectAPIError(t, deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", approve, website(fresh)), http.StatusBadRequest, "A1001")
	expectAPIError(t, deviceCall(completeQuickLogin, http.MethodPost, "quicklogin", poll, device), http.StatusBadRequest, "A5004")
	expectAPIError(t, deviceCall(completeQuickLogin, http.MethodPost, "quicklogin", approvedPoll, device), http.StatusBadRequest, "A5004")
}

func TestDeviceLoginRateLimits(t *testing.T) {
	t.Run("an account approves five codes per 15 minutes", func(t *testing.T) {
		user, _ := setupDeviceLogins(t)
		fresh, _ := websiteSession(t, user, time.Minute)
		for range 5 {
			expectAPIError(t, deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", `{"token":"AAAA-AAAA"}`, website(fresh)), http.StatusBadRequest, "A1001")
		}
		approve, _ := startDeviceLogin(t, requestQuickLoginToken, "quicklogin", website(nil))
		w := deviceCall(verifyQuickLoginToken, http.MethodPut, "quicklogin", approve, website(fresh))
		expectAPIError(t, w, http.StatusTooManyRequests, "A9008")
		if got := w.Header().Get("Retry-After"); got != "900" {
			t.Fatalf("Retry-After = %q, want 900", got)
		}
	})

	t.Run("a code is polled at most twice every two seconds", func(t *testing.T) {
		setupDeviceLogins(t)
		_, poll := startDeviceLogin(t, requestPassiveLoginToken, "passivelogin?client=desktop&device=PC", desktopApp)
		for range 300 {
			expectAPIError(t, deviceCall(completePassiveLogin, http.MethodPost, "passivelogin", poll, desktopApp), http.StatusBadRequest, "A5015")
		}
		// The desktop app keeps polling on 429.
		expectAPIError(t, deviceCall(completePassiveLogin, http.MethodPost, "passivelogin", poll, desktopApp), http.StatusTooManyRequests, "A9011")
	})
}

// A passkey registered before octanox ("<user id>:<name>" handle, jsoniter JSON, "fenc:", no
// credential hash yet) keeps signing in; the signature counter must move forward every time.
func TestPasskeyLoginWithLegacyPasskey(t *testing.T) {
	user, _ := setupCredentials(t)
	enableLegacyTOTP(t, user)
	t.Setenv("FQDN", authtest.PasskeyRPID)
	t.Setenv("FIDO_ENC_KEY", testOTPKey)
	t.Setenv("FIDO_ENC_KEY_V2", "")
	box, err := nox.NewFIDOSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	var audits []string
	if err := authpkg.InitializePasskeys(box, nox.NewStateStore(cache.Redis), func(_ context.Context, e noxauth.AuditEvent) { audits = append(audits, e.Type) }); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.AutoMigrate(&entities.Fido2Login{}); err != nil {
		t.Fatal(err)
	}

	passkey := authtest.NewPasskey(t, []byte(user.ID.String()+":Laptop"))
	plain, err := jsoniter.MarshalToString(passkey.Credential(3))
	if err != nil {
		t.Fatal(err)
	}
	legacyData, err := box.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Create(&entities.Fido2Login{UserID: user.ID, DisplayName: "Laptop", Name: "Laptop", Data: legacyData}).Error; err != nil {
		t.Fatal(err)
	}
	stored := func() entities.Fido2Login {
		var login entities.Fido2Login
		if err := db.DB.Where("user_id = ?", user.ID).First(&login).Error; err != nil {
			t.Fatal(err)
		}
		return login
	}
	signIn := func(signCount uint32, userVerified bool) *httptest.ResponseRecorder {
		var started struct {
			State   string                       `json:"state"`
			Options protocol.CredentialAssertion `json:"options"`
		}
		if err := json.Unmarshal(postAuth(beginLoginFido2, "", "198.51.100.8").Body.Bytes(), &started); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login/fido2/end?state="+started.State, strings.NewReader(passkey.SignIn(t, started.Options.Response.Challenge, signCount, userVerified)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Origin", "https://app.example")
		endLoginFido2(c)
		return w
	}

	// A user-verified passkey is both factors: no TOTP step despite TOTP on the account.
	expectSignedIn(t, signIn(5, true))
	var amr string
	db.DB.Raw("SELECT amr FROM refresh_tokens WHERE user_id = ?", user.ID).Scan(&amr)
	if !strings.Contains(amr, "hwk") {
		t.Fatalf("session amr = %q, want a passkey", amr)
	}
	login := stored()
	if login.SignCount != 5 || login.CredentialIDHash == nil || *login.CredentialIDHash != noxwebauthn.HashCredentialID(passkey.ID) || login.Data == legacyData || !strings.HasPrefix(login.Data, "fenc:") {
		t.Fatalf("passkey after sign-in = count %d, hash %v, data %q; want count 5, its hash and the credential re-encrypted", login.SignCount, login.CredentialIDHash, login.Data)
	}

	// Without user verification the passkey does not sign in and the counter stays.
	expectAPIError(t, signIn(6, false), http.StatusBadRequest, "A1019")

	// A counter that does not move forward means a cloned passkey: refused and disabled.
	expectAPIError(t, signIn(5, true), http.StatusForbidden, "A3007")
	if login := stored(); !login.Disabled || login.SignCount != 5 {
		t.Fatalf("cloned passkey = disabled %v, count %d; want disabled at count 5", login.Disabled, login.SignCount)
	}
	if !slices.Contains(audits, noxauth.AuditCredentialCloned) {
		t.Fatalf("audit events = %v, want %s", audits, noxauth.AuditCredentialCloned)
	}
	expectAPIError(t, signIn(7, true), http.StatusBadRequest, "A1009")
}

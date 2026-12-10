package users

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/auth/nox"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	noxwebauthn "github.com/sevenitynet/octanox/auth/webauthn"
)

func TestSensitiveUserRoutesRejectLegacyBearerOnlyIdentityTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Setenv("JWT_IDENTITY_SECRET", strings.Repeat("i", 32))
	t.Setenv("FRONTEND_URL", "https://app.example")
	t.Setenv("BACKEND_URL", "https://api.example")
	legacyToken := mustLegacyIdentityToken(t, strings.Repeat("i", 32))

	tests := []struct {
		name        string
		handler     gin.HandlerFunc
		method      string
		target      string
		params      gin.Params
		body        string
		contentType string
	}{
		{name: "get user", handler: getUser, method: http.MethodGet, target: "/users/@me", params: gin.Params{{Key: "id", Value: "@me"}}},
		{name: "admin get users", handler: adminGetUsers, method: http.MethodGet, target: "/users/admin/"},
		{name: "get fido2 links", handler: getFido2Links, method: http.MethodGet, target: "/users/link/fido2/all"},
		{name: "disable totp", handler: disableTotp, method: http.MethodPost, target: "/users/totp/disable", body: `{\"code\":\"123456\"}`, contentType: "application/json"},
		{name: "unlink discord", handler: unlinkDiscord, method: http.MethodDelete, target: "/users/link/discord"},
		{name: "set locale", handler: setLocale, method: http.MethodPatch, target: "/users/locale?locale=en"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			req := httptest.NewRequest(tt.method, "https://api.example"+tt.target, strings.NewReader(tt.body))
			req.Header.Set("Authorization", "Bearer "+legacyToken)
			req.Header.Set("Origin", "https://app.example")
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			ctx.Request = req
			ctx.Params = tt.params

			tt.handler(ctx)

			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, http.StatusUnauthorized, recorder.Body.String())
			}
		})
	}
}

func TestChangeEmailDoesNotRequireExistingBrowserSessionBeforeValidatingRouteInput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/users/not-a-uuid/change-email", strings.NewReader(`{"emailChangeToken":"token-ref"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Params = gin.Params{{Key: "id", Value: "not-a-uuid"}}

	changeEmail(ctx)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body = %s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
	}
}

func TestActivationAndResetRoutesRequireBodyTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)

	userID := uuid.New().String()
	tests := []struct {
		name    string
		handler gin.HandlerFunc
		method  string
		target  string
		body    string
		params  gin.Params
	}{
		{name: "activate ignores query token", handler: activateUser, method: http.MethodPost, target: "/users/" + userID + "/activate?activation=token-ref", body: `{}`, params: gin.Params{{Key: "id", Value: userID}}},
		{name: "reset ignores query token", handler: resetPassword, method: http.MethodPut, target: "/users/" + userID + "/password-reset?ret=token-ref", body: `{"password":"Password123!"}`, params: gin.Params{{Key: "id", Value: userID}}},
		{name: "change email ignores query token", handler: changeEmail, method: http.MethodPost, target: "/users/" + userID + "/change-email?ect=token-ref", body: `{}`, params: gin.Params{{Key: "id", Value: userID}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(tt.method, tt.target, strings.NewReader(tt.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Params = tt.params

			tt.handler(ctx)

			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
			}
		})
	}
}

func TestRequestPasswordResetRequiresBodyEmail(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name   string
		target string
		body   string
	}{
		{name: "ignores query email", target: "/users/password-reset/request?email=test@example.com", body: `{}`},
		{name: "requires json body", target: "/users/password-reset/request", body: ``},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, tt.target, strings.NewReader(tt.body))
			ctx.Request.Header.Set("Content-Type", "application/json")

			requestPasswordReset(ctx)

			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, http.StatusBadRequest, recorder.Body.String())
			}
		})
	}
}

func mustLegacyIdentityToken(t *testing.T, secret string) string {
	t.Helper()

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "Ruehrstaat Auth",
		"aud": "ruehrstaat.org",
		"sub": uuid.New().String(),
		"exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(),
		"nbf": time.Now().Unix(),
	})

	tokenString, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("SignedString() returned error: %v", err)
	}

	return tokenString
}

func TestDiscordLinkCallbackRedirectsBrowserFailuresToFrontend(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_URL", "https://frontend.ruehrstaat.org/app")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/users/link/discord/callback", nil)
	c.Request.Header.Set("Accept", "text/html,application/xhtml+xml")

	discordLinkCallback(c)

	if w.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusTemporaryRedirect)
	}
	location := w.Header().Get("Location")
	if location != "https://frontend.ruehrstaat.org/app?rs=1&success=false" {
		t.Fatalf("Location = %q, want %q", location, "https://frontend.ruehrstaat.org/app?rs=1&success=false")
	}
}

const discordUserJSON = `{"id":"80351110224678912","username":"cmdr","discriminator":"1234"}`

// beginDiscordLinkFlow starts a link from a fresh website session of user and returns that
// session, the state Discord sends back with and the cookie that binds it to the browser.
func beginDiscordLinkFlow(t *testing.T, user *entities.User) (uuid.UUID, string, *http.Cookie) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/users/link/discord", nil)
	pair, rstErr := auth.CreateTokenPairForUser(c, user)
	if rstErr != nil {
		t.Fatal(rstErr)
	}

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/users/link/discord?redirect_to="+url.QueryEscape("https://app.example/de/settings"), nil)
	c.Request.Header.Set("Origin", "https://app.example")
	c.Request.AddCookie(&http.Cookie{Name: "refresh_token", Value: pair.RefreshToken})
	beginDiscordLink(c)
	var body struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.URL == "" {
		t.Fatalf("begin = %d %s, want an authorize URL", w.Code, w.Body.String())
	}
	authorize, err := url.Parse(body.URL)
	if err != nil || authorize.Query().Get("redirect_uri") != "https://api.example/v1/users/link/discord/callback" {
		t.Fatalf("authorize URL = %q, want the link callback", body.URL)
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Value == authorize.Query().Get("state") {
			return pair.SessionID, cookie.Value, cookie
		}
	}
	t.Fatalf("begin set no cookie for the state, Set-Cookie %q", w.Header().Values("Set-Cookie"))
	return uuid.Nil, "", nil
}

// TestDiscordLinkCallback runs the callback as the navigation from Discord it is: no access
// token, no Origin, only the state cookie.
func TestDiscordLinkCallback(t *testing.T) {
	tests := []struct {
		name   string
		before func(t *testing.T, user *entities.User, sessionID uuid.UUID)
		linked bool
	}{
		{name: "links the account", linked: true},
		{name: "refuses a signed-out session", before: func(t *testing.T, _ *entities.User, sessionID uuid.UUID) {
			mustExec(t, "UPDATE refresh_tokens SET is_revoked = true WHERE id = ?", sessionID)
		}},
		{name: "refuses another account's session", before: func(t *testing.T, _ *entities.User, sessionID uuid.UUID) {
			mustExec(t, "INSERT INTO users (id, cmdr_name, is_activated, is_banned) VALUES (?, 'Other', true, false)", uuid.New())
			mustExec(t, "UPDATE refresh_tokens SET user_id = (SELECT id FROM users WHERE cmdr_name = 'Other') WHERE id = ?", sessionID)
		}},
		{name: "refuses a session no longer fresh", before: func(t *testing.T, _ *entities.User, sessionID uuid.UUID) {
			mustExec(t, "UPDATE refresh_tokens SET auth_time = ? WHERE id = ?", time.Now().Add(-auth.FreshBrowserSessionMaxAge-time.Minute), sessionID)
		}},
		{name: "refuses a Discord account linked elsewhere", before: func(t *testing.T, _ *entities.User, _ uuid.UUID) {
			mustExec(t, "INSERT INTO users (id, cmdr_name, is_activated, is_banned, discord_id) VALUES (?, 'Other', true, false, '80351110224678912')", uuid.New())
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user := authtest.Setup(t)
			if err := auth.InitializeSessions(nil); err != nil {
				t.Fatal(err)
			}
			if err := auth.InitializeDiscord(nox.NewStateStore(cache.Redis)); err != nil {
				t.Fatal(err)
			}
			authtest.StubDiscord(t, discordUserJSON)
			sessionID, state, cookie := beginDiscordLinkFlow(t, user)
			if tt.before != nil {
				tt.before(t, user, sessionID)
			}

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "https://api.example/v1/users/link/discord/callback?code=oauth-code&state="+state, nil)
			c.Request.AddCookie(cookie)
			discordLinkCallback(c)

			want := "https://app.example/de/settings?rs=1&success=" + strconv.FormatBool(tt.linked)
			if got := w.Header().Get("Location"); got != want {
				t.Fatalf("callback = %d to %q, want %q", w.Code, got, want)
			}
			var discordID, discordName *string
			if err := db.DB.Raw("SELECT discord_id, discord_name FROM users WHERE id = ?", user.ID).Row().Scan(&discordID, &discordName); err != nil {
				t.Fatal(err)
			}
			if linked := discordID != nil && *discordID == "80351110224678912" && discordName != nil && *discordName == "cmdr#1234"; linked != tt.linked {
				t.Fatalf("discord_id %v, discord_name %v; want linked = %v", discordID, discordName, tt.linked)
			}
		})
	}
}

func mustExec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if err := db.DB.Exec(statement, args...).Error; err != nil {
		t.Fatal(err)
	}
}

// Adding a passkey needs a recent sign-in and never replaces a stored passkey.
func TestPasskeyRegistration(t *testing.T) {
	user := authtest.Setup(t)
	t.Setenv("FQDN", authtest.PasskeyRPID)
	t.Setenv("FIDO_ENC_KEY", "abcdefghijklmnopqrstuvwxyz012345")
	t.Setenv("FIDO_ENC_KEY_V2", "")
	if err := auth.InitializeSessions(nil); err != nil {
		t.Fatal(err)
	}
	box, err := nox.NewFIDOSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.InitializePasskeys(box, nox.NewStateStore(cache.Redis), nil); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.AutoMigrate(&entities.Fido2Login{}); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.Create(&entities.Fido2Login{UserID: user.ID, DisplayName: "Laptop", Name: "Laptop", Data: "laptop"}).Error; err != nil {
		t.Fatal(err)
	}

	signIn, _ := gin.CreateTestContext(httptest.NewRecorder())
	signIn.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/auth/login", nil)
	pair, rstErr := auth.CreateTokenPairForUser(signIn, user)
	if rstErr != nil {
		t.Fatal(rstErr.Error())
	}
	call := func(handler gin.HandlerFunc, target string, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "https://api.example/v1/users/link/fido2/"+target, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Origin", "https://app.example")
		c.Request.Header.Set("Authorization", "Bearer "+pair.IdenityToken)
		c.Request.AddCookie(&http.Cookie{Name: "refresh_token", Value: pair.RefreshToken})
		handler(c)
		return w
	}
	expectCode := func(w *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if w.Code != status || !strings.Contains(w.Body.String(), `"code":"`+code+`"`) {
			t.Fatalf("answer = %d %s, want %d %s", w.Code, w.Body.String(), status, code)
		}
	}
	begin := func(name string) (string, []byte) {
		t.Helper()
		w := call(beginFido2Link, "begin?display_name="+url.QueryEscape(name), "")
		var started struct {
			State   string                      `json:"state"`
			Options protocol.CredentialCreation `json:"options"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || started.State == "" {
			t.Fatalf("begin %q = %d %s", name, w.Code, w.Body.String())
		}
		handle, _ := started.Options.Response.User.ID.(string)
		if raw, err := base64.RawURLEncoding.DecodeString(handle); err != nil || len(raw) != 16 || started.Options.Response.AuthenticatorSelection.UserVerification != protocol.VerificationRequired {
			t.Fatalf("registration options = user id %q, user verification %q; want 16 bytes and required", handle, started.Options.Response.AuthenticatorSelection.UserVerification)
		}
		return started.State, started.Options.Response.Challenge
	}
	stored := func(name string) *entities.Fido2Login {
		var logins []entities.Fido2Login
		db.DB.Where("user_id = ? AND display_name = ?", user.ID, name).Find(&logins)
		if len(logins) == 0 {
			return nil
		}
		return &logins[0]
	}

	expectCode(call(beginFido2Link, "begin?display_name=Laptop", ""), http.StatusConflict, "A3006")
	expectCode(call(beginFido2Link, "begin?display_name="+strings.Repeat("ü", 65), ""), http.StatusBadRequest, "DTO1002")

	phone := authtest.NewPasskey(t, nil)
	state, challenge := begin("Phone")
	if w := call(endFido2Link, "end?state="+state, phone.Register(t, challenge, true)); w.Code != http.StatusOK {
		t.Fatalf("finish = %d %s, want the passkey stored", w.Code, w.Body.String())
	}
	if login := stored("Phone"); login == nil || login.CredentialIDHash == nil || *login.CredentialIDHash != noxwebauthn.HashCredentialID(phone.ID) || login.Algorithm != -7 || !strings.HasPrefix(login.Data, "fenc:") {
		t.Fatalf("stored passkey = %+v, want its credential hash, ES256 and encrypted data", login)
	}

	// The same authenticator again, under another name.
	state, challenge = begin("Tablet")
	expectCode(call(endFido2Link, "end?state="+state, phone.Register(t, challenge, true)), http.StatusBadRequest, "A1019")
	if stored("Tablet") != nil {
		t.Fatal("a second registration of the same passkey was stored")
	}

	// The name got taken while the authenticator was asked: the stored passkey stays.
	state, challenge = begin("Desk")
	if err := db.DB.Create(&entities.Fido2Login{UserID: user.ID, DisplayName: "Desk", Name: "Desk", Data: "desk"}).Error; err != nil {
		t.Fatal(err)
	}
	expectCode(call(endFido2Link, "end?state="+state, authtest.NewPasskey(t, nil).Register(t, challenge, true)), http.StatusConflict, "A3006")
	if login := stored("Desk"); login == nil || login.Data != "desk" {
		t.Fatalf("passkey after a duplicate name = %+v, want it unchanged", login)
	}

	// Without user verification nothing is stored.
	state, challenge = begin("Key")
	expectCode(call(endFido2Link, "end?state="+state, authtest.NewPasskey(t, nil).Register(t, challenge, false)), http.StatusBadRequest, "A1019")

	// A sign-in older than 15 minutes can neither start nor finish adding a passkey.
	state, challenge = begin("Old")
	db.DB.Model(&entities.RefreshToken{}).Where("id = ?", pair.SessionID).Update("auth_time", time.Now().Add(-time.Hour))
	expectCode(call(beginFido2Link, "begin?display_name=Stale", ""), http.StatusPreconditionRequired, "A2014")
	expectCode(call(endFido2Link, "end?state="+state, authtest.NewPasskey(t, nil).Register(t, challenge, true)), http.StatusPreconditionRequired, "A2014")
	if stored("Old") != nil {
		t.Fatal("a passkey was added without a recent sign-in")
	}
}

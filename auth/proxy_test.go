package auth

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestUsesSecureTransport(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		request *http.Request
		want    bool
	}{
		{
			name:    "tls request",
			request: &http.Request{TLS: &tls.ConnectionState{Version: tls.VersionTLS13}, Header: make(http.Header)},
			want:    true,
		},
		{
			name:    "forwarded proto ignored from untrusted remote",
			request: &http.Request{RemoteAddr: "198.51.100.10:1234", Header: http.Header{"X-Forwarded-Proto": []string{"https"}}},
			want:    false,
		},
		{
			name:    "forwarded proto accepted from trusted remote",
			env:     "198.51.100.10/32",
			request: &http.Request{RemoteAddr: "198.51.100.10:1234", Header: http.Header{"X-Forwarded-Proto": []string{"https"}}},
			want:    true,
		},
		{
			name:    "forwarded header accepted from trusted remote",
			env:     "198.51.100.10/32",
			request: &http.Request{RemoteAddr: "198.51.100.10:1234", Header: http.Header{"Forwarded": []string{"for=192.0.2.1;proto=https;by=203.0.113.5"}}},
			want:    true,
		},
		{
			name:    "plain http request",
			request: &http.Request{RemoteAddr: "198.51.100.10:1234", Header: make(http.Header)},
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", tt.env)
			if got := RequestUsesSecureTransport(tt.request); got != tt.want {
				t.Fatalf("RequestUsesSecureTransport() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRefreshCookieSameSiteMode(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		request *http.Request
		want    http.SameSite
	}{
		{name: "default lax", env: "", request: &http.Request{Header: make(http.Header)}, want: http.SameSiteLaxMode},
		{name: "strict config", env: "strict", request: &http.Request{Header: make(http.Header)}, want: http.SameSiteStrictMode},
		{name: "none requires secure transport", env: "none", request: &http.Request{TLS: &tls.ConnectionState{Version: tls.VersionTLS13}, Header: make(http.Header)}, want: http.SameSiteNoneMode},
		{name: "none falls back on insecure transport", env: "none", request: &http.Request{Header: make(http.Header)}, want: http.SameSiteLaxMode},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("REFRESH_COOKIE_SAMESITE", tt.env)
			if got := RefreshCookieSameSiteMode(tt.request); got != tt.want {
				t.Fatalf("RefreshCookieSameSiteMode() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOriginGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_URL", "https://app.example/path")
	t.Setenv("BACKEND_URL", "https://api.example")
	t.Setenv("CORS_ALLOWED_ORIGINS", "")

	tests := []struct {
		name    string
		method  string
		cookie  bool
		origin  string
		referer string
		want    int
	}{
		{name: "allows frontend origin", method: http.MethodPost, cookie: true, origin: "https://app.example", want: http.StatusOK},
		{name: "allows backend referer without origin", method: http.MethodPost, cookie: true, referer: "https://api.example/v1/auth/refresh", want: http.StatusOK},
		{name: "rejects missing headers", method: http.MethodPost, cookie: true, want: http.StatusForbidden},
		{name: "rejects foreign origin", method: http.MethodDelete, cookie: true, origin: "https://evil.example", want: http.StatusForbidden},
		{name: "rejects foreign origin despite trusted referer", method: http.MethodPost, cookie: true, origin: "https://evil.example", referer: "https://app.example/settings", want: http.StatusForbidden},
		{name: "ignores requests without the refresh cookie", method: http.MethodPost, origin: "https://evil.example", want: http.StatusOK},
		{name: "ignores reads", method: http.MethodGet, cookie: true, origin: "https://evil.example", want: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := gin.New()
			router.Use(OriginGuard(func(c *gin.Context, _ error) { c.AbortWithStatus(http.StatusForbidden) }))
			router.Handle(tt.method, "/v1/auth/refresh", func(c *gin.Context) { c.Status(http.StatusOK) })

			request := httptest.NewRequest(tt.method, "https://api.example/v1/auth/refresh", nil)
			if tt.cookie {
				request.AddCookie(&http.Cookie{Name: "refresh_token", Value: "token"})
			}
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			if tt.referer != "" {
				request.Header.Set("Referer", tt.referer)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, request)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d", w.Code, tt.want)
			}
		})
	}
}

func TestValidateSessionEstablishingRequest(t *testing.T) {
	tests := []struct {
		name         string
		frontend     string
		backend      string
		cors         string
		origin       string
		referer      string
		secFetchSite string
		userAgent    string
		accept       string
		wantErr      bool
		wantErrCode  string
	}{
		{name: "allows trusted browser origin", frontend: "https://app.example", origin: "https://app.example", userAgent: "Mozilla/5.0", accept: "application/json", wantErr: false},
		{name: "rejects browser without origin metadata", frontend: "https://app.example", userAgent: "Mozilla/5.0", accept: "application/json", wantErr: true, wantErrCode: "A4000"},
		{name: "rejects browser sec fetch metadata without trusted origin", frontend: "https://app.example", userAgent: "Mozilla/5.0", accept: "application/json", secFetchSite: "same-origin", wantErr: true, wantErrCode: "A4000"},
		{name: "allows non browser request without origin metadata", frontend: "https://app.example", userAgent: "Go-http-client/1.1", accept: "application/json", wantErr: false},
		{name: "rejects mismatched browser origin", frontend: "https://app.example", origin: "https://evil.example", userAgent: "Mozilla/5.0", accept: "application/json", wantErr: true, wantErrCode: "A4000"},
		{name: "rejects mismatched origin despite trusted referer", frontend: "https://app.example", origin: "https://evil.example", referer: "https://app.example/login", userAgent: "Mozilla/5.0", accept: "application/json", wantErr: true, wantErrCode: "A4000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FRONTEND_URL", tt.frontend)
			t.Setenv("BACKEND_URL", tt.backend)
			t.Setenv("CORS_ALLOWED_ORIGINS", tt.cors)

			request := &http.Request{TLS: &tls.ConnectionState{Version: tls.VersionTLS13}, Header: make(http.Header)}
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			if tt.referer != "" {
				request.Header.Set("Referer", tt.referer)
			}
			if tt.secFetchSite != "" {
				request.Header.Set("Sec-Fetch-Site", tt.secFetchSite)
			}
			if tt.userAgent != "" {
				request.Header.Set("User-Agent", tt.userAgent)
			}
			if tt.accept != "" {
				request.Header.Set("Accept", tt.accept)
			}

			err := ValidateSessionEstablishingRequest(request)
			if tt.wantErr {
				if err == nil {
					t.Fatal("ValidateSessionEstablishingRequest() error = nil, want error")
				}
				if err.Code() != tt.wantErrCode {
					t.Fatalf("ValidateSessionEstablishingRequest() code = %q, want %q", err.Code(), tt.wantErrCode)
				}
				return
			}

			if err != nil {
				t.Fatalf("ValidateSessionEstablishingRequest() error = %v, want nil", err)
			}
		})
	}
}

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	rstauth "ruehrstaat-backend/auth"
)

func TestShouldCaptureSentryEvent(t *testing.T) {
	tests := []struct {
		statusCode int
		want       bool
	}{
		{statusCode: http.StatusBadRequest, want: false},
		{statusCode: http.StatusUnauthorized, want: false},
		{statusCode: http.StatusTooManyRequests, want: false},
		{statusCode: http.StatusInternalServerError, want: true},
		{statusCode: http.StatusBadGateway, want: true},
	}

	for _, tt := range tests {
		if got := shouldCaptureSentryEvent(tt.statusCode); got != tt.want {
			t.Fatalf("status %d: expected %t, got %t", tt.statusCode, tt.want, got)
		}
	}
}

func TestSanitizeRequestForSentryRedactsSensitiveAuthData(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/refresh?token=secret&code=1234", strings.NewReader(`{"refreshToken":"secret"}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Cookie", "refresh_token=secret-cookie")
	req.Header.Set("X-API-Key", "secret-key")
	req.Header.Set("X-RST-Token", "secret-rst-token")
	req.Header.Set("X-RST-Client-Id", "secret-client-id")
	req.Header.Set("X-RST-Client-Secret", "secret-client-secret")
	req.Header.Set("X-RST-User-Id", "secret-user-id")
	req.Header.Set("Content-Type", "application/json")

	sanitized := sanitizeRequestForSentry(req)

	if got := sanitized.Header.Get("Authorization"); got != "" {
		t.Fatalf("expected authorization header to be redacted, got %q", got)
	}

	if got := sanitized.Header.Get("Cookie"); got != "" {
		t.Fatalf("expected cookie header to be redacted, got %q", got)
	}

	if got := sanitized.Header.Get("X-API-Key"); got != "" {
		t.Fatalf("expected api key header to be redacted, got %q", got)
	}

	for _, header := range []string{"X-RST-Token", "X-RST-Client-Id", "X-RST-Client-Secret", "X-RST-User-Id"} {
		if got := sanitized.Header.Get(header); got != "" {
			t.Fatalf("expected %s header to be redacted, got %q", header, got)
		}
	}

	if got := sanitized.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("expected non-sensitive headers to be preserved, got %q", got)
	}

	if sanitized.URL.RawQuery != "" {
		t.Fatalf("expected query string to be removed, got %q", sanitized.URL.RawQuery)
	}

	if sanitized.RequestURI != "/v1/auth/refresh" {
		t.Fatalf("expected request uri to be reduced to path, got %q", sanitized.RequestURI)
	}

	body, err := io.ReadAll(sanitized.Body)
	if err != nil {
		t.Fatalf("expected sanitized body to be readable: %v", err)
	}

	if len(body) != 0 {
		t.Fatalf("expected request body to be removed, got %q", string(body))
	}
}

func TestTrustedProxiesFromEnv(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "127.0.0.1/32, 10.0.0.0/8 , ::1/128")

	trusted, err := rstauth.TrustedProxiesFromEnv()
	if err != nil {
		t.Fatalf("TrustedProxiesFromEnv() error = %v, want nil", err)
	}

	want := []string{"127.0.0.1/32", "10.0.0.0/8", "::1/128"}
	if len(trusted) != len(want) {
		t.Fatalf("TrustedProxiesFromEnv() len = %d, want %d", len(trusted), len(want))
	}
	for i := range want {
		if trusted[i] != want[i] {
			t.Fatalf("TrustedProxiesFromEnv()[%d] = %q, want %q", i, trusted[i], want[i])
		}
	}
}

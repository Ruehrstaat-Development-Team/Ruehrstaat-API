package auth

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestGetIdentityTokenSecret(t *testing.T) {
	t.Run("missing secret panics", func(t *testing.T) {
		assertPanicContains(t, "JWT_IDENTITY_SECRET is required", func() {
			t.Setenv("JWT_IDENTITY_SECRET", strings.Repeat("x", 32))
			if err := os.Unsetenv("JWT_IDENTITY_SECRET"); err != nil {
				t.Fatalf("failed to unset JWT_IDENTITY_SECRET: %v", err)
			}
			_ = getIdentityTokenSecret()
		})
	})

	t.Run("short secret panics", func(t *testing.T) {
		assertPanicContains(t, "at least 32 characters", func() {
			t.Setenv("JWT_IDENTITY_SECRET", "too-short")
			_ = getIdentityTokenSecret()
		})
	})

	t.Run("valid secret returned", func(t *testing.T) {
		expected := strings.Repeat("a", 32)
		t.Setenv("JWT_IDENTITY_SECRET", expected)
		if got := getIdentityTokenSecret(); got != expected {
			t.Fatalf("getIdentityTokenSecret() = %q, want %q", got, expected)
		}
	})
}

func assertPanicContains(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatalf("expected panic containing %q", want)
		}
		if !strings.Contains(fmt.Sprint(recovered), want) {
			t.Fatalf("panic = %v, want substring %q", recovered, want)
		}
	}()

	fn()
}

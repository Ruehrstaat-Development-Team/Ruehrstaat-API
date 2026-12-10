package auth

import (
	"testing"

	"github.com/google/uuid"
)

func TestResolvePasskeyUserHandle(t *testing.T) {
	id := uuid.New()
	tests := []struct {
		name    string
		handle  []byte
		subject string
		hint    string
	}{
		{"raw uuid of a new passkey", id[:], id.String(), ""},
		{"uuid string", []byte(id.String()), id.String(), ""},
		{"handle from before octanox names the passkey", []byte(id.String() + ":Laptop:Chrome"), id.String(), "Laptop:Chrome"},
		{"handle without a name", []byte(id.String() + ":"), "", ""},
		{"handle without a user id", []byte("not-a-valid-handle"), "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			subject, hint, err := resolvePasskeyUserHandle(t.Context(), tt.handle)
			if subject != tt.subject || hint != tt.hint || (err == nil) != (tt.subject != "") {
				t.Fatalf("resolvePasskeyUserHandle() = %q, %q, %v; want %q, %q", subject, hint, err, tt.subject, tt.hint)
			}
		})
	}
}

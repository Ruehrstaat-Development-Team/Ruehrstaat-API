package nox

import (
	"encoding/base64"
	"strings"
	"testing"

	noxauth "github.com/sevenitynet/octanox/auth"
)

// Values the code before octanox encrypted must open through the octanox SecretBox.
func TestSecretBoxReadsExistingValues(t *testing.T) {
	key16 := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	key24 := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef01234567"))
	key32 := "abcdefghijklmnopqrstuvwxyz012345"
	otherKey32 := base64.StdEncoding.EncodeToString([]byte("ZYXWVUTSRQPONMLKJIHGFEDCBA987654"))

	// Secrets as the removed auth.OtpEncryptString and util.FidoEncryptString stored them.
	legacy := func(stored string) func(string) (string, error) {
		return func(string) (string, error) { return stored, nil }
	}

	tests := []struct {
		name       string
		legacyEnv  string
		legacyKey  string
		primaryKey string
		encrypt    func(string) (string, error)
		newBox     func() (*noxauth.SecretBox, error)
		prefix     string
	}{
		{"otp with a 32-byte key", "OTP_ENC_KEY", key32, "", legacy("enc:r7nC62dzP7p9XPDQbNwiWMwWr/oH54tANUKJOy/bW1go5SwyQtGS8U/syi4="), NewOTPSecretBox, "enc:"},
		{"otp with a 24-byte key and a new primary", "OTP_ENC_KEY", key24, otherKey32, legacy("enc:LuuxGhdrB2ui4oyl9alO8e2CIkzX0MvXhLyR0+UM2hBhEvhS4PTouJMWbjA="), NewOTPSecretBox, "enc:"},
		{"fido with a 32-byte key", "FIDO_ENC_KEY", key32, "", legacy("fenc:IhXsljSDgZcSsfst/8xITUJjaTZfdxk+brUyM8JdxhEsJ3OJLyXWIqIN27Q="), NewFIDOSecretBox, "fenc:"},
		{"fido with a 16-byte key and a new primary", "FIDO_ENC_KEY", key16, key32, legacy("fenc:whpzPL87gL6ziMVLnoApkNxcZ7AJNhY/FbY71Tl2e1mhmM+WoYUuE/wDAj4="), NewFIDOSecretBox, "fenc:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.legacyEnv, tt.legacyKey)
			t.Setenv(tt.legacyEnv+"_V2", tt.primaryKey)

			stored, err := tt.encrypt("JBSWY3DPEHPK3PXP")
			if err != nil {
				t.Fatal(err)
			}
			box, err := tt.newBox()
			if err != nil || box == nil {
				t.Fatalf("new secret box: %v, %v", box, err)
			}
			if got, err := box.Decrypt(stored); err != nil || got != "JBSWY3DPEHPK3PXP" {
				t.Fatalf("Decrypt(existing value) = %q, %v", got, err)
			}
			if got, err := box.Decrypt("JBSWY3DPEHPK3PXP"); err != nil || got != "JBSWY3DPEHPK3PXP" {
				t.Fatalf("Decrypt(plaintext legacy value) = %q, %v", got, err)
			}

			fresh, err := box.Encrypt("new secret")
			if err != nil || !strings.HasPrefix(fresh, tt.prefix) {
				t.Fatalf("Encrypt() = %q, %v; want prefix %q", fresh, err, tt.prefix)
			}
			if got, err := box.Decrypt(fresh); err != nil || got != "new secret" {
				t.Fatalf("Decrypt(new value) = %q, %v", got, err)
			}
		})
	}

	t.Run("a short legacy key alone cannot encrypt", func(t *testing.T) {
		t.Setenv("FIDO_ENC_KEY", key16)
		t.Setenv("FIDO_ENC_KEY_V2", "")
		if box, err := NewFIDOSecretBox(); err == nil {
			t.Fatalf("NewFIDOSecretBox() = %v, want an error asking for FIDO_ENC_KEY_V2", box)
		}
	})
}

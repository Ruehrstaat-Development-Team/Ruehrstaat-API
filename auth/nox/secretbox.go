package nox

import (
	"fmt"
	"os"

	"ruehrstaat-backend/util"

	noxauth "github.com/sevenitynet/octanox/auth"
)

// NewOTPSecretBox opens TOTP secrets written by auth.OtpEncryptString ("enc:" + OTP_ENC_KEY).
func NewOTPSecretBox() (*noxauth.SecretBox, error) {
	return newSecretBox("enc:", "OTP_ENC_KEY", "OTP_ENC_KEY_V2")
}

// NewFIDOSecretBox opens passkey credentials written by util.FidoEncryptString ("fenc:" + FIDO_ENC_KEY).
func NewFIDOSecretBox() (*noxauth.SecretBox, error) {
	return newSecretBox("fenc:", "FIDO_ENC_KEY", "FIDO_ENC_KEY_V2")
}

// newSecretBox encrypts with the 32-byte key in primaryEnv, or with the legacy key when that is
// already 32 bytes. octanox only encrypts with AES-256; a 16 or 24-byte legacy key stays
// decrypt-only and then needs primaryEnv. The legacy key is parsed with the same function
// that encrypted the stored values. Values without the prefix are read as plaintext, as today.
// A missing key is an error: octanox would store plaintext with a nil box, and the current code
// refuses to encrypt without a key too.
func newSecretBox(prefix, legacyEnv, primaryEnv string) (*noxauth.SecretBox, error) {
	var legacy []byte
	if os.Getenv(legacyEnv) != "" {
		parsed, err := util.ParseRequiredAESKey(legacyEnv)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", legacyEnv, err)
		}
		legacy = parsed
	}

	var primary []byte
	if raw := os.Getenv(primaryEnv); raw != "" {
		parsed, err := noxauth.ParseEnvKey(raw, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", primaryEnv, err)
		}
		primary = parsed
	}

	var previous [][]byte
	switch {
	case primary != nil && legacy != nil:
		previous = [][]byte{legacy}
	case primary != nil:
	case len(legacy) == 32:
		primary = legacy
	case legacy != nil:
		return nil, fmt.Errorf("%s is a %d-byte key; set %s to a 32-byte key to encrypt new values", legacyEnv, len(legacy), primaryEnv)
	default:
		return nil, fmt.Errorf("%s is not set; set it (or %s) to encrypt new values", legacyEnv, primaryEnv)
	}

	box, err := noxauth.NewSecretBox(prefix, primary, previous)
	if err != nil {
		return nil, fmt.Errorf("%s secret box: %w", legacyEnv, err)
	}
	box.AllowPlaintextLegacy = true
	return box, nil
}

package auth

import (
	"strings"
	"testing"

	noxauth "github.com/sevenitynet/octanox/auth"
	"golang.org/x/crypto/bcrypt"
)

func TestValidatePasswordStrength(t *testing.T) {
	tests := []struct {
		name     string
		password string
		wantErr  bool
	}{
		{name: "too short", password: "Aa1!test", wantErr: true},
		{name: "missing uppercase", password: "lowercase1!x", wantErr: true},
		{name: "missing lowercase", password: "UPPERCASE1!X", wantErr: true},
		{name: "missing number", password: "NoNumbers!!", wantErr: true},
		{name: "missing special", password: "NoSpecial12", wantErr: true},
		{name: "valid exact minimum", password: "Abcdef1!xy", wantErr: false},
		{name: "valid long password", password: "StrongPassword1!", wantErr: false},
		{name: "longer than argon2id takes", password: "Aa1!" + strings.Repeat("x", 1021), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validatePasswordStrength(tt.password)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validatePasswordStrength(%q) error = %v, wantErr %v", tt.password, err, tt.wantErr)
			}
			if err != nil && err != ErrPasswordTooWeak {
				t.Fatalf("validatePasswordStrength(%q) returned unexpected error: %v", tt.password, err)
			}
		})
	}
}

// Every failed check costs one bcrypt and one Argon2id verification, so the time of a failed
// login does not tell unknown, bcrypt and Argon2id accounts apart. The stored hash decides what
// Verify itself runs; the decoy must add the other algorithm.
func TestFailedPasswordChecksRunBothAlgorithms(t *testing.T) {
	const password = "Str0ng!Password"
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	argon2Hash, err := passwords.Hash(password)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		password  string
		hash      string
		wantDecoy *noxauth.PasswordHasher // nil: no decoy
	}{
		{name: "unknown account", password: password, hash: "", wantDecoy: argon2Decoy},
		{name: "wrong password on bcrypt", password: "Wr0ng!Password", hash: string(bcryptHash), wantDecoy: argon2Decoy},
		{name: "over 72 bytes on bcrypt", password: password + strings.Repeat("x", 72), hash: string(bcryptHash), wantDecoy: argon2Decoy},
		{name: "wrong password on argon2id", password: "Wr0ng!Password", hash: argon2Hash, wantDecoy: passwords},
		{name: "right password on bcrypt", password: password, hash: string(bcryptHash)},
		{name: "right password on argon2id", password: password, hash: argon2Hash},
		{name: "too long for any hash", password: strings.Repeat("x", noxauth.MaxArgon2PasswordBytes+1), hash: argon2Hash},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var decoys []*noxauth.PasswordHasher
			previous := decoyCheck
			decoyCheck = func(decoy *noxauth.PasswordHasher, _ string) { decoys = append(decoys, decoy) }
			t.Cleanup(func() { decoyCheck = previous })

			_, verifyErr := verifyPassword(tt.password, tt.hash)
			if tt.wantDecoy == nil {
				if len(decoys) != 0 {
					t.Fatalf("verifyPassword() ran %d decoys, want none", len(decoys))
				}
				return
			}
			if verifyErr == nil || len(decoys) != 1 || decoys[0] != tt.wantDecoy {
				t.Fatalf("verifyPassword() error = %v with decoys %v, want a failure and one decoy %p", verifyErr, decoys, tt.wantDecoy)
			}
		})
	}
}

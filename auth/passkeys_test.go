package auth

import (
	"testing"

	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	noxwebauthn "github.com/sevenitynet/octanox/auth/webauthn"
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

// A sign-in that loaded a passkey must not write over a passkey registered under the same name
// since, nor reset a counter another sign-in advanced meanwhile.
func TestPasskeyStoreWritesOnlyTheLoadedCredential(t *testing.T) {
	user := authtest.Setup(t)
	if err := db.DB.AutoMigrate(&entities.Fido2Login{}); err != nil {
		t.Fatal(err)
	}
	insert := func(hash string, count uint32) {
		t.Helper()
		db.DB.Where("user_id = ?", user.ID).Delete(&entities.Fido2Login{})
		row := entities.Fido2Login{UserID: user.ID, DisplayName: "Laptop", Name: "Laptop", Data: "new", CredentialIDHash: &hash, SignCount: count}
		if err := db.DB.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	load := func() entities.Fido2Login {
		t.Helper()
		var row entities.Fido2Login
		if err := db.DB.Where("user_id = ?", user.ID).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	stale := noxwebauthn.CredentialRecord{Subject: user.ID.String(), DisplayName: "Laptop", EncryptedData: "old", CredentialIDHash: "deleted-key", SignCount: 9}
	store := passkeyStore{}

	insert("replacement-key", 1)
	if err := store.UpdateCredentialAfterAssertion(t.Context(), stale); err != noxwebauthn.ErrNoCredentials {
		t.Fatalf("update of a replaced passkey error = %v, want %v", err, noxwebauthn.ErrNoCredentials)
	}
	if err := store.DisableCredential(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if row := load(); row.Data != "new" || row.SignCount != 1 || row.Disabled {
		t.Fatalf("replacement passkey changed by a stale sign-in: %+v", row)
	}

	insert("same-key", 1)
	zero := noxwebauthn.CredentialRecord{Subject: user.ID.String(), DisplayName: "Laptop", EncryptedData: "old", CredentialIDHash: "same-key", SignCount: 0}
	if err := store.UpdateCredentialAfterAssertion(t.Context(), zero); err != noxwebauthn.ErrNoCredentials {
		t.Fatalf("counter-less update over an advanced counter error = %v, want %v", err, noxwebauthn.ErrNoCredentials)
	}
	if row := load(); row.SignCount != 1 {
		t.Fatalf("sign_count = %d, want 1", row.SignCount)
	}
}

package nox

import (
	"context"
	"testing"

	"ruehrstaat-backend/db/entities"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	jsoniter "github.com/json-iterator/go"
	noxwebauthn "github.com/sevenitynet/octanox/auth/webauthn"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestBackfillPasskeyHashes(t *testing.T) {
	t.Setenv("FIDO_ENC_KEY", "abcdefghijklmnopqrstuvwxyz012345")
	t.Setenv("FIDO_ENC_KEY_V2", "")
	database, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.AutoMigrate(&entities.Fido2Login{}); err != nil {
		t.Fatal(err)
	}

	// Stored the way passkeys were before octanox: jsoniter JSON in the "fenc:" format, which the
	// FIDO secret box writes byte for byte like the removed util.FidoEncryptString.
	credID := []byte{0xde, 0xad, 0xbe, 0xef, 0x01}
	plain, err := jsoniter.MarshalToString(webauthn.Credential{ID: credID, Authenticator: webauthn.Authenticator{SignCount: 7}})
	if err != nil {
		t.Fatal(err)
	}
	box, err := NewFIDOSecretBox()
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := box.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	user := uuid.New()
	done := "already-filled"
	for _, login := range []entities.Fido2Login{
		{UserID: user, DisplayName: "encrypted", Name: "encrypted", Data: encrypted},
		{UserID: user, DisplayName: "broken", Name: "broken", Data: "fenc:bm90IGEgY2lwaGVydGV4dA=="},
		{UserID: user, DisplayName: "done", Name: "done", Data: "{}", CredentialIDHash: &done},
	} {
		if err := database.Create(&login).Error; err != nil {
			t.Fatal(err)
		}
	}

	for range 2 {
		if err := BackfillPasskeyHashes(context.Background(), database); err != nil {
			t.Fatalf("BackfillPasskeyHashes() error = %v", err)
		}
	}

	var logins []entities.Fido2Login
	if err := database.Order("display_name").Find(&logins).Error; err != nil {
		t.Fatal(err)
	}
	got := map[string]entities.Fido2Login{}
	for _, login := range logins {
		got[login.DisplayName] = login
	}
	if h := got["encrypted"].CredentialIDHash; h == nil || *h != noxwebauthn.HashCredentialID(credID) || got["encrypted"].SignCount != 7 {
		t.Fatalf("encrypted passkey = hash %v, sign count %d; want %s and 7", h, got["encrypted"].SignCount, noxwebauthn.HashCredentialID(credID))
	}
	if h := got["broken"].CredentialIDHash; h != nil {
		t.Fatalf("broken passkey got hash %q, want it skipped", *h)
	}
	if h := got["done"].CredentialIDHash; h == nil || *h != done {
		t.Fatalf("already filled passkey hash = %v, want it untouched", h)
	}
}

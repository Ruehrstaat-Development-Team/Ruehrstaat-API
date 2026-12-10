package auth

import (
	stdErrors "errors"
	"testing"

	"ruehrstaat-backend/auth/authtest"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"

	"github.com/sevenitynet/octanox/auth/totp"
)

// A code checked against one pending secret must not activate another: BeginEnroll may replace
// the secret between VerifyEnroll's check and its activation.
func TestTOTPActivationRefusesAReplacedSecret(t *testing.T) {
	user := authtest.Setup(t)
	subject := user.ID.String()
	store := totpStore{}
	load := func() entities.User {
		t.Helper()
		var row entities.User
		if err := db.DB.Where("id = ?", user.ID).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}

	if err := store.SavePendingSecret(t.Context(), subject, "enc:checked"); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePendingSecret(t.Context(), subject, "enc:replacement"); err != nil {
		t.Fatal(err)
	}
	err := store.ActivateSecretIfMatch(t.Context(), subject, "enc:checked", []string{"backup"})
	if !stdErrors.Is(err, totp.ErrSecretChanged) {
		t.Fatalf("activation of a replaced secret error = %v, want %v", err, totp.ErrSecretChanged)
	}
	if row := load(); row.OtpVerified || len(row.OtpBackupCodes) != 0 {
		t.Fatalf("after a refused activation verified = %v, backup codes %v; want neither", row.OtpVerified, row.OtpBackupCodes)
	}

	if err := store.ActivateSecretIfMatch(t.Context(), subject, "enc:replacement", []string{"backup"}); err != nil {
		t.Fatal(err)
	}
	if row := load(); !row.OtpVerified || *row.OtpSecret != "enc:replacement" || len(row.OtpBackupCodes) != 1 {
		t.Fatalf("after activation verified = %v, secret %v, backup codes %v; want the replacement active", row.OtpVerified, *row.OtpSecret, row.OtpBackupCodes)
	}
}

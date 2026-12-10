package auth

import (
	"context"
	stdErrors "errors"
	"fmt"
	"strings"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/user_service"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lib/pq"
	noxauth "github.com/sevenitynet/octanox/auth"
	"github.com/sevenitynet/octanox/auth/totp"
	"gorm.io/gorm"
)

const totpMethod = "totp"

// totpService checks TOTP and backup codes everywhere. Set by InitializeCredentials.
var totpService *totp.Service

// BeginTOTPEnrollment stores a new, not yet verified secret and returns its otpauth:// URL.
func BeginTOTPEnrollment(ctx context.Context, user *entities.User) (string, *errors.RstError) {
	enrollment, err := totpService.BeginEnroll(ctx, user.ID.String(), user.Email)
	if stdErrors.Is(err, totp.ErrAlreadyEnrolled) {
		return "", ErrOTPAlreadySet
	}
	if err != nil {
		return "", errors.NewFromError(err)
	}
	return enrollment.URL, nil
}

// VerifyTOTPEnrollment activates the pending secret with a code from it and returns new backup codes.
func VerifyTOTPEnrollment(c *gin.Context, user *entities.User, code string) ([]string, *errors.RstError) {
	codes, err := totpService.VerifyEnroll(noxauth.WithClientIP(c.Request.Context(), c.ClientIP()), user.ID.String(), code)
	switch {
	case err == nil:
		return codes, nil
	case stdErrors.Is(err, totp.ErrNotEnrolled):
		return nil, ErrOTPIsNotSet
	case stdErrors.Is(err, totp.ErrAlreadyEnrolled):
		return nil, ErrOTPAlreadyVerified
	case stdErrors.Is(err, totp.ErrSecretChanged):
		// A new secret replaced the one the code is from; the code is wrong for the new one.
		return nil, ErrInvalidOTPCode
	}
	return nil, noxError(c, err, ErrInvalidOTPCode)
}

// DisableTOTP turns TOTP off after checking a TOTP or backup code.
func DisableTOTP(c *gin.Context, user *entities.User, code string) *errors.RstError {
	err := totpService.Disable(noxauth.WithClientIP(c.Request.Context(), c.ClientIP()), user.ID.String(), code)
	switch {
	case err == nil:
		return nil
	case stdErrors.Is(err, totp.ErrNotEnrolled):
		return ErrOTPIsNotSet
	}
	return noxError(c, err, ErrInvalidOTPCode)
}

// RemoveTOTP turns TOTP off for an admin, without a code.
func RemoveTOTP(c *gin.Context, admin *entities.User, userID uuid.UUID) *errors.RstError {
	err := totpService.AdminRemove(c.Request.Context(), admin.ID.String(), userID.String(), c.ClientIP())
	if stdErrors.Is(err, totp.ErrNotEnrolled) {
		return ErrOTPIsNotSet
	}
	if err != nil {
		return errors.NewFromError(err)
	}
	return nil
}

// verifySecondFactor checks the TOTP or backup code that changing credentials needs on accounts
// with TOTP. It spends the login's per-account TOTP budget.
func verifySecondFactor(c *gin.Context, user *entities.User, code *string) *errors.RstError {
	if !user.HasTwoFactor() {
		return nil
	}
	if code == nil || strings.TrimSpace(*code) == "" {
		return ErrUserOtpMissing
	}
	subject := user.ID.String()
	if err := mfaLimit.reserve(c, subject); err != nil {
		return err
	}
	if err := totpService.Verify(c.Request.Context(), subject, noxauth.MFAFactor{Method: totpMethod, Code: *code}); err != nil {
		return noxError(c, err, ErrUserOtpWrong)
	}
	mfaLimit.reset(c, subject)
	return nil
}

// totpStore keeps TOTP in the users.otp_* columns. Secrets are SecretBox values ("enc:"); backup
// codes are octanox hashes or, from before, "enc:" values of the plain code.
type totpStore struct{}

var (
	_ totp.Store                   = totpStore{}
	_ totp.CompareAndActivateStore = totpStore{}
)

func (totpStore) GetSecret(ctx context.Context, subject string) (string, bool, error) {
	id, err := uuid.Parse(subject)
	if err != nil {
		return "", false, nil
	}
	user := &entities.User{}
	if err := db.DB.WithContext(ctx).Where("id = ?", id).First(user).Error; err != nil {
		if stdErrors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("load totp secret: %w", err)
	}
	if !user.OtpActive || user.OtpSecret == nil {
		return "", false, nil
	}
	return *user.OtpSecret, user.OtpVerified, nil
}

func (totpStore) SavePendingSecret(ctx context.Context, subject, storedSecret string) error {
	return withLockedSubject(ctx, subject, func(tx *gorm.DB, user *entities.User) error {
		if user.HasTwoFactor() {
			return totp.ErrAlreadyEnrolled
		}
		user.OtpSecret = &storedSecret
		user.OtpActive = true
		user.OtpVerified = false
		return user_service.SaveUserColumns(ctx, tx, user, "OtpSecret", "OtpActive", "OtpVerified")
	})
}

// ActivateSecret is only there for totp.Store: the service activates through ActivateSecretIfMatch.
func (totpStore) ActivateSecret(ctx context.Context, subject string, hashedBackupCodes []string) error {
	return activatePendingSecret(ctx, subject, nil, hashedBackupCodes)
}

// ActivateSecretIfMatch activates the pending secret only if it is still the one the code was
// checked against; a BeginEnroll in between replaced it and gets totp.ErrSecretChanged.
func (totpStore) ActivateSecretIfMatch(ctx context.Context, subject, expectedStoredSecret string, hashedBackupCodes []string) error {
	return activatePendingSecret(ctx, subject, &expectedStoredSecret, hashedBackupCodes)
}

// activatePendingSecret activates the pending secret, if expected is set only while it is still
// *expected.
func activatePendingSecret(ctx context.Context, subject string, expected *string, hashedBackupCodes []string) error {
	return withLockedSubject(ctx, subject, func(tx *gorm.DB, user *entities.User) error {
		if !user.OtpActive || user.OtpSecret == nil {
			return totp.ErrNotEnrolled
		}
		if user.OtpVerified {
			return totp.ErrAlreadyEnrolled
		}
		if expected != nil && *user.OtpSecret != *expected {
			return totp.ErrSecretChanged
		}
		user.OtpVerified = true
		user.OtpBackupCodes = pq.StringArray(hashedBackupCodes)
		return user_service.SaveUserColumns(ctx, tx, user, "OtpVerified", "OtpBackupCodes")
	})
}

func (totpStore) Disable(ctx context.Context, subject string) error {
	return withLockedSubject(ctx, subject, func(tx *gorm.DB, user *entities.User) error {
		if !user.OtpActive {
			return totp.ErrNotEnrolled
		}
		user.OtpActive = false
		user.OtpVerified = false
		user.OtpSecret = nil
		user.OtpBackupCodes = pq.StringArray{} // the column is NOT NULL
		return user_service.SaveUserColumns(ctx, tx, user, "OtpActive", "OtpVerified", "OtpSecret", "OtpBackupCodes")
	})
}

func (totpStore) ConsumeBackupCode(ctx context.Context, subject string, matcher func(stored string) bool) (bool, error) {
	consumed := false
	err := withLockedSubject(ctx, subject, func(tx *gorm.DB, user *entities.User) error {
		for i, stored := range user.OtpBackupCodes {
			if matcher(stored) {
				user.OtpBackupCodes = append(user.OtpBackupCodes[:i:i], user.OtpBackupCodes[i+1:]...)
				consumed = true
				return user_service.SaveUserColumns(ctx, tx, user, "OtpBackupCodes")
			}
		}
		return nil
	})
	return consumed, err
}

func withLockedSubject(ctx context.Context, subject string, fn func(tx *gorm.DB, user *entities.User) error) error {
	id, err := uuid.Parse(subject)
	if err != nil {
		return fmt.Errorf("totp subject: %w", err)
	}
	return user_service.WithLockedUser(ctx, db.DB, id, fn)
}

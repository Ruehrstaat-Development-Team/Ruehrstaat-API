package auth

import (
	"context"
	"net/url"
	"strings"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/mailer"
	"ruehrstaat-backend/mailer/mails"
	"ruehrstaat-backend/services/locale"
	"ruehrstaat-backend/services/user_service"
	"ruehrstaat-backend/util"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lindell/go-burner-email-providers/burner"
	"gorm.io/gorm"
)

const (
	activationLinkRefCategory    = "activation_link_ref"
	passwordResetLinkRefCategory = "password_reset_link_ref"
	emailChangeLinkRefCategory   = "email_change_link_ref"
)

func ResolveActivationTokenReference(value string) string {
	return resolveFrontendTokenReference(activationLinkRefCategory, value)
}

func DeleteActivationTokenReference(value string) {
	deleteFrontendTokenReference(activationLinkRefCategory, value)
}

func ResolvePasswordResetTokenReference(value string) string {
	return resolveFrontendTokenReference(passwordResetLinkRefCategory, value)
}

func DeletePasswordResetTokenReference(value string) {
	deleteFrontendTokenReference(passwordResetLinkRefCategory, value)
}

func ResolveEmailChangeTokenReference(value string) string {
	return resolveFrontendTokenReference(emailChangeLinkRefCategory, value)
}

func DeleteEmailChangeTokenReference(value string) {
	deleteFrontendTokenReference(emailChangeLinkRefCategory, value)
}

func buildChangeEmailConfirmationMail(user *entities.User, newEmail string, ref string) (string, mails.ChangeEmailMail) {
	return newEmail, mails.ChangeEmailMail{UserID: user.ID, Email: newEmail, CmdrName: user.CmdrName, Ref: ref}
}

func mailLocaleForUser(user *entities.User) string {
	if user != nil && locale.DoesLocaleExist(user.Locale) {
		return user.Locale
	}
	return "en"
}

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func ValidateUserEmailAddress(email string) *errors.RstError {
	email = NormalizeEmail(email)
	if !util.IsEmailValid(email) || burner.IsBurnerEmail(email) {
		return ErrInvalidEmail
	}

	return nil
}

func normalizedEmailWhereClause() string {
	return "LOWER(REGEXP_REPLACE(email, '^[[:space:]]+|[[:space:]]+$', '', 'g')) = ?"
}

func normalizedEmailWhereClauseExcludingID() string {
	return normalizedEmailWhereClause() + " AND id <> ?"
}

func NormalizedEmailWhereClauseExcludingID() string {
	return normalizedEmailWhereClauseExcludingID()
}

func acquireNormalizedEmailLock(tx *gorm.DB, email string) error {
	if tx == nil || tx.Dialector.Name() != "postgres" {
		return nil
	}
	normalized := NormalizeEmail(email)
	if normalized == "" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "email_ci:"+normalized).Error
}

func AcquireNormalizedEmailLock(tx *gorm.DB, email string) error {
	return acquireNormalizedEmailLock(tx, email)
}

func FindUniqueUserByEmail(ctx context.Context, email string, out *entities.User) *errors.RstError {
	email = NormalizeEmail(email)
	var users []entities.User
	if err := db.DB.WithContext(ctx).Where(normalizedEmailWhereClause(), email).Limit(2).Find(&users).Error; err != nil {
		return errors.NewDBErrorFromError(err)
	}
	if len(users) == 0 {
		return ErrUserNotFound
	}
	if len(users) > 1 {
		return ErrEmailAmbiguous
	}
	if out != nil {
		*out = users[0]
	}
	return nil
}

func hasOtherUserWithNormalizedEmail(ctx context.Context, tx *gorm.DB, email string, excludedID uuid.UUID) (bool, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return false, nil
	}

	existing := &entities.User{}
	if err := tx.WithContext(ctx).Where(normalizedEmailWhereClauseExcludingID(), email, excludedID).Limit(1).Find(existing).Error; err != nil {
		return false, err
	}

	return existing.ID != uuid.Nil, nil
}

func isDuplicateEmailError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") && strings.Contains(msg, "email")
}

func Register(c *gin.Context, email string, password string, cmdrName string, asAdmin bool) *errors.RstError {
	email = NormalizeEmail(email)
	// The CMDR name is the only name an account has: the roster, carriers and mails show it.
	cmdrName = strings.TrimSpace(cmdrName)
	if cmdrName == "" {
		return ErrCmdrNameRequired
	}

	var user *entities.User
	activationToken := ""
	txErr := db.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := ValidateUserEmailAddress(email); err != nil {
			return err.Error()
		}
		if err := acquireNormalizedEmailLock(tx, email); err != nil {
			return err
		}

		existing := &entities.User{}
		if res := tx.WithContext(c.Request.Context()).Where(normalizedEmailWhereClause(), email).Limit(1).Find(existing); res.Error != nil {
			if res.Error != gorm.ErrRecordNotFound {
				return res.Error
			}
		}
		if existing.ID != uuid.Nil {
			return ErrEmailTaken.Error()
		}

		if err := validatePasswordStrength(password); err != nil {
			return err.Error()
		}

		hashed, err := hashPassword(password)
		if err != nil {
			return err
		}

		user = &entities.User{ID: uuid.New(), Email: email, Password: hashed, CmdrName: cmdrName, IsAdmin: asAdmin, IsActivated: asAdmin}
		if !asAdmin {
			var genErr *errors.RstError
			activationToken, genErr = generateCustomToken(user.ID.String(), "Ruehrstaat-Squadron Account Activation", 72)
			if genErr != nil {
				return genErr.Error()
			}
			hashedToken := util.HashToken(activationToken)
			user.ActivationToken = &hashedToken
		}

		if res := tx.WithContext(c.Request.Context()).Create(user); res.Error != nil {
			if isDuplicateEmailError(res.Error) {
				return ErrEmailTaken.Error()
			}
			return res.Error
		}

		if !asAdmin {
			if activationToken == "" {
				var genErr *errors.RstError
				activationToken, genErr = generateCustomToken(user.ID.String(), "Ruehrstaat-Squadron Account Activation", 72)
				if genErr != nil {
					return genErr.Error()
				}
				hashedToken := util.HashToken(activationToken)
				user.ActivationToken = &hashedToken
				if err := tx.WithContext(c.Request.Context()).Model(user).Update("activation_token", hashedToken).Error; err != nil {
					return err
				}
			}
		}

		return nil
	})
	if txErr != nil {
		switch txErr.Error() {
		case ErrInvalidEmail.String():
			logging.LogRegistrationFailed(email, c.ClientIP(), "invalid_email")
			return ErrInvalidEmail
		case ErrEmailTaken.String():
			logging.LogRegistrationFailed(email, c.ClientIP(), "email_taken")
			return ErrEmailTaken
		case ErrPasswordTooWeak.String():
			logging.LogRegistrationFailed(email, c.ClientIP(), "weak_password")
			return ErrPasswordTooWeak
		default:
			logging.LogRegistrationFailed(email, c.ClientIP(), "db_or_tx_failure")
			return errors.NewDBErrorFromError(txErr)
		}
	}

	if user != nil {
		logging.LogRegistrationSuccess(user.ID, email, c.ClientIP())
	}

	if !asAdmin && user != nil {
		if err := sendActivationMail(user, activationToken); err != nil {
			return suppressCommittedMailFailure(c, err)
		}
	}

	return nil
}

func suppressCommittedMailFailure(c *gin.Context, err *errors.RstError) *errors.RstError {
	if err == nil {
		return nil
	}
	if err != mailer.ErrFailedToSendEmail {
		return err
	}
	c.Error(err.Error())
	return nil
}

func sendActivationMail(user *entities.User, token string) *errors.RstError {
	ref := createFrontendTokenReference(activationLinkRefCategory, token)
	return mailer.SendMailGraceful(user.Email, mails.ActivationMail{UserID: user.ID, Email: user.Email, CmdrName: user.CmdrName, Ref: ref}, mailLocaleForUser(user))
}

func GenerateActivationToken(c *gin.Context, user *entities.User) *errors.RstError {
	token, err := generateCustomToken(user.ID.String(), "Ruehrstaat-Squadron Account Activation", 72)
	if err != nil {
		return err
	}

	hashed := util.HashToken(token)
	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		lockedUser.ActivationToken = &hashed
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "ActivationToken")
	}); err != nil {
		return errors.NewDBErrorFromError(err)
	}

	return suppressCommittedMailFailure(c, sendActivationMail(user, token))
}

func ActivateAccount(c *gin.Context, userID uuid.UUID, token string) *errors.RstError {
	unescaped, qerr := url.QueryUnescape(token)
	if qerr != nil {
		return errors.NewFromError(qerr)
	}

	decoded, err := decodeToken(getIdentityTokenSecret(), unescaped, "Ruehrstaat-Squadron Account Activation")
	if err != nil || decoded.Subject != userID {
		return ErrInvalidActivationToken
	}

	var userEmail string
	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, userID, func(tx *gorm.DB, lockedUser *entities.User) error {
		userEmail = lockedUser.Email
		if lockedUser.ActivationToken == nil {
			return ErrUserAlreadyActivated.Error()
		}
		if util.HashToken(token) != *lockedUser.ActivationToken {
			logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventAccountActivationFail, UserID: &lockedUser.ID, Email: lockedUser.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "invalid_token"})
			return ErrInvalidActivationToken.Error()
		}
		lockedUser.IsActivated = true
		lockedUser.ActivationToken = nil
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "IsActivated", "ActivationToken")
	}); err != nil {
		if err == gorm.ErrRecordNotFound {
			return ErrUserNotFound
		}
		switch err.Error() {
		case ErrUserAlreadyActivated.String():
			return ErrUserAlreadyActivated
		case ErrInvalidActivationToken.String():
			return ErrInvalidActivationToken
		default:
			return errors.NewDBErrorFromError(err)
		}
	}

	logging.LogAccountActivated(userID, userEmail, c.ClientIP())
	return nil
}

func GenerateResetPasswordToken(c *gin.Context, user *entities.User) *errors.RstError {
	token, err := generateCustomToken(user.ID.String(), "Ruehrstaat-Squadron Account Passwort Reset", 1)
	if err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventPasswordResetFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "token_generation_failed"})
		return err
	}

	hashed := util.HashToken(token)
	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		lockedUser.PasswordResetToken = &hashed
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "PasswordResetToken")
	}); err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventPasswordResetFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "db_update_failed"})
		return errors.NewDBErrorFromError(err)
	}

	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventPasswordResetRequest, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true})
	ref := createFrontendTokenReference(passwordResetLinkRefCategory, token)
	if err := mailer.SendMailGraceful(user.Email, mails.PasswordResetMail{UserID: user.ID, Totp: user.HasTwoFactor(), CmdrName: user.CmdrName, Ref: ref}, mailLocaleForUser(user)); err != nil {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventPasswordResetFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "mail_send_failed"})
		return suppressCommittedMailFailure(c, err)
	}
	return nil
}

func ResetPassword(c *gin.Context, userID uuid.UUID, token string, password string, otp *string) *errors.RstError {
	unescaped, qerr := url.QueryUnescape(token)
	if qerr != nil {
		return errors.NewFromError(qerr)
	}

	decoded, err := decodeToken(getIdentityTokenSecret(), unescaped, "Ruehrstaat-Squadron Account Passwort Reset")
	if err != nil || decoded.Subject != userID {
		return ErrInvalidResetToken
	}

	if err := validatePasswordStrength(password); err != nil {
		return err
	}

	user := &entities.User{}
	if err := db.DB.WithContext(c.Request.Context()).Where("id = ?", userID).First(user).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return ErrUserNotFound
		}
		return errors.NewDBErrorFromError(err)
	}
	fail := func(reason string, rstErr *errors.RstError) *errors.RstError {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventPasswordResetFailed, UserID: &userID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: reason})
		return rstErr
	}
	if rstErr := checkResetToken(user, token); rstErr != nil {
		return fail("invalid_token", rstErr)
	}
	if rstErr := verifySecondFactor(c, user, otp); rstErr != nil {
		return fail("invalid_otp", rstErr)
	}

	hashed, herr := hashPassword(password)
	if herr != nil {
		return errors.NewFromError(herr)
	}

	var tokenErr, otpErr *errors.RstError
	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, userID, func(tx *gorm.DB, lockedUser *entities.User) error {
		// The token is single use: a concurrent reset with it may have won.
		if tokenErr = checkResetToken(lockedUser, token); tokenErr != nil {
			return nil
		}
		// The second factor was checked, or skipped, for the TOTP state read before.
		if lockedUser.HasTwoFactor() != user.HasTwoFactor() {
			otpErr = ErrUserOtpMissing
			return nil
		}
		lockedUser.Password = hashed
		lockedUser.PasswordResetToken = nil
		if err := user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "Password", "PasswordResetToken"); err != nil {
			return err
		}
		if err := RevokeAllSessionsForUserTx(c.Request.Context(), tx, lockedUser.ID); err != nil {
			return err
		}
		return RevokeApiTokensForUser(c.Request.Context(), tx, lockedUser.ID)
	}); err != nil {
		if err == gorm.ErrRecordNotFound {
			return ErrUserNotFound
		}
		return errors.NewDBErrorFromError(err)
	}
	if tokenErr != nil {
		return fail("invalid_token", tokenErr)
	}
	if otpErr != nil {
		return fail("invalid_otp", otpErr)
	}

	logging.LogPasswordReset(userID, user.Email, c.ClientIP())
	return nil
}

func checkResetToken(user *entities.User, token string) *errors.RstError {
	if user.PasswordResetToken == nil {
		return ErrResetNotRequested
	}
	if util.HashToken(token) != *user.PasswordResetToken {
		return ErrInvalidResetToken
	}
	return nil
}

// changedSinceCheck compares the locked user with the snapshot a credential change checked the
// password and second factor against. A concurrent password change wins; a concurrent TOTP
// change needs the check again. It returns the failure reason to log and the answer.
func changedSinceCheck(checked *entities.User, locked *entities.User) (string, *errors.RstError) {
	if locked.Password != checked.Password {
		return "invalid_credentials", ErrInvalidCredentials
	}
	if locked.HasTwoFactor() != checked.HasTwoFactor() {
		return "invalid_otp", ErrUserOtpMissing
	}
	return "", nil
}

func ChangePassword(c *gin.Context, user *entities.User, oldPassword string, newPassword string, otp *string) *errors.RstError {
	fail := func(reason string, rstErr *errors.RstError) *errors.RstError {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventPasswordChangeFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: reason})
		return rstErr
	}
	if err := validatePasswordStrength(newPassword); err != nil {
		return fail("weak_password", err)
	}
	if err := changePasswordLimit.reserve(c, user.ID.String()); err != nil {
		return fail("rate_limited", err)
	}
	// No upgrade of the old hash: it is replaced below.
	if _, err := verifyPassword(oldPassword, user.Password); err != nil {
		return fail("invalid_credentials", ErrInvalidCredentials)
	}
	if err := verifySecondFactor(c, user, otp); err != nil {
		return fail("invalid_otp", err)
	}

	hashed, err := hashPassword(newPassword)
	if err != nil {
		return errors.NewFromError(err)
	}

	var reason string
	var lockErr *errors.RstError
	if err := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if reason, lockErr = changedSinceCheck(user, lockedUser); lockErr != nil {
			return nil
		}
		lockedUser.Password = hashed
		if err := user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "Password"); err != nil {
			return err
		}
		if err := RevokeAllSessionsForUserTx(c.Request.Context(), tx, lockedUser.ID); err != nil {
			return err
		}
		return RevokeApiTokensForUser(c.Request.Context(), tx, lockedUser.ID)
	}); err != nil {
		return errors.NewDBErrorFromError(err)
	}
	if lockErr != nil {
		return fail(reason, lockErr)
	}

	changePasswordLimit.reset(c, user.ID.String())
	logging.LogPasswordChanged(user.ID, user.Email, c.ClientIP())
	return nil
}

func InitiateEmailChange(c *gin.Context, user *entities.User, newEmail string, password string, otp *string) *errors.RstError {
	newEmail = NormalizeEmail(newEmail)
	if err := ValidateUserEmailAddress(newEmail); err != nil {
		return err
	}
	fail := func(reason string, rstErr *errors.RstError) *errors.RstError {
		logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventEmailChangeFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: reason})
		return rstErr
	}
	if err := changeEmailLimit.reserve(c, user.ID.String()); err != nil {
		return fail("rate_limited", err)
	}
	ok, upgradeErr := checkPassword(c.Request.Context(), user, password)
	if upgradeErr != nil {
		_ = c.Error(upgradeErr)
	}
	if !ok {
		return fail("invalid_credentials", ErrInvalidCredentials)
	}
	if err := verifySecondFactor(c, user, otp); err != nil {
		return fail("invalid_otp", err)
	}

	token, err := generateCustomToken(user.ID.String(), "Ruehrstaat-Squadron email change", 72)
	if err != nil {
		return err
	}
	hashed := util.HashToken(token)

	var reason string
	var lockErr *errors.RstError
	err2 := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if reason, lockErr = changedSinceCheck(user, lockedUser); lockErr != nil {
			return nil
		}
		if err := acquireNormalizedEmailLock(tx, newEmail); err != nil {
			return err
		}

		var existing entities.User
		if err := tx.Where(normalizedEmailWhereClauseExcludingID(), newEmail, lockedUser.ID).First(&existing).Error; err == nil {
			return ErrEmailTaken.Error()
		} else if err != nil && err != gorm.ErrRecordNotFound {
			return err
		}

		lockedUser.NewEmail = &newEmail
		lockedUser.EmailChangeToken = &hashed
		return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "NewEmail", "EmailChangeToken")
	})
	if err2 != nil {
		if err2.Error() == ErrEmailTaken.String() {
			return ErrEmailTaken
		}
		return errors.NewDBErrorFromError(err2)
	}
	if lockErr != nil {
		return fail(reason, lockErr)
	}
	changeEmailLimit.reset(c, user.ID.String())

	ref := createFrontendTokenReference(emailChangeLinkRefCategory, token)
	receiver, mail := buildChangeEmailConfirmationMail(user, newEmail, ref)
	err = mailer.SendMailGraceful(receiver, mail, mailLocaleForUser(user))
	if err != nil {
		_ = user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
			lockedUser.EmailChangeToken = nil
			lockedUser.NewEmail = nil
			return user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "EmailChangeToken", "NewEmail")
		})
		return err
	}

	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventEmailChangeRequest, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true, Details: map[string]any{"new_email": newEmail}})
	return nil
}

func ChangeEmail(c *gin.Context, user *entities.User, token string) *errors.RstError {
	unescaped, qerr := url.QueryUnescape(token)
	if qerr != nil {
		return errors.NewFromError(qerr)
	}

	decoded, err := decodeToken(getIdentityTokenSecret(), unescaped, "Ruehrstaat-Squadron email change")
	if err != nil || decoded.Subject != user.ID {
		return ErrInvalidEmailChangeToken
	}

	err2 := user_service.WithLockedUser(c.Request.Context(), db.DB, user.ID, func(tx *gorm.DB, lockedUser *entities.User) error {
		if lockedUser.EmailChangeToken == nil || lockedUser.NewEmail == nil {
			return ErrEmailChangeNotRequested.Error()
		}
		if err := acquireNormalizedEmailLock(tx, *lockedUser.NewEmail); err != nil {
			return err
		}
		if util.HashToken(token) != *lockedUser.EmailChangeToken {
			return ErrInvalidEmailChangeToken.Error()
		}

		taken, err := hasOtherUserWithNormalizedEmail(c.Request.Context(), tx, *lockedUser.NewEmail, lockedUser.ID)
		if err != nil {
			return err
		}
		if taken {
			return ErrEmailTaken.Error()
		}

		lockedUser.Email = *lockedUser.NewEmail
		lockedUser.NewEmail = nil
		lockedUser.EmailChangeToken = nil
		if err := user_service.SaveUserColumns(c.Request.Context(), tx, lockedUser, "Email", "NewEmail", "EmailChangeToken"); err != nil {
			if isDuplicateEmailError(err) {
				return ErrEmailTaken.Error()
			}
			return err
		}

		user.Email = lockedUser.Email
		user.NewEmail = nil
		user.EmailChangeToken = nil
		return nil
	})
	if err2 != nil {
		switch err2.Error() {
		case ErrEmailChangeNotRequested.String():
			return ErrEmailChangeNotRequested
		case ErrInvalidEmailChangeToken.String():
			logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventEmailChangeFailed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: false, ErrorReason: "invalid_token"})
			return ErrInvalidEmailChangeToken
		case ErrEmailTaken.String():
			return ErrEmailTaken
		default:
			return errors.NewDBErrorFromError(err2)
		}
	}

	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventEmailChanged, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true})
	return nil
}

package auth

import (
	"context"
	stdErrors "errors"
	"fmt"
	"os"
	"strings"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"

	"github.com/gin-gonic/gin"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/google/uuid"
	noxauth "github.com/sevenitynet/octanox/auth"
	noxwebauthn "github.com/sevenitynet/octanox/auth/webauthn"
	"gorm.io/gorm"
)

const passkeyMethod = "webauthn"

// passkeys runs passkey registration and sign-in. Set by InitializePasskeys.
var passkeys *noxwebauthn.Service

// errPasskeyNameTaken is the store's answer to a second passkey of a user under the same name.
var errPasskeyNameTaken = stdErrors.New("passkey name already used by this user")

// InitializePasskeys sets up passkeys. They sign in through the login pipeline, so it runs after
// InitializeCredentials. octanox requires user verification for registration and sign-in.
func InitializePasskeys(secrets *noxauth.SecretBox, states noxauth.OAuthStateStore, audit noxauth.AuditSink) error {
	service, err := noxwebauthn.NewService(noxwebauthn.Config{
		RPDisplayName:      "Ruehrstaat-Squadron",
		RPID:               os.Getenv("FQDN"),
		RPOrigins:          []string{os.Getenv("FRONTEND_URL")},
		StateStore:         states,
		SecretBox:          secrets,
		Store:              passkeyStore{},
		UserHandleResolver: resolvePasskeyUserHandle,
		Audit:              audit,
	})
	if err != nil {
		return fmt.Errorf("passkey service: %w", err)
	}
	passkeys = service
	return nil
}

// BeginPasskeyRegistration starts adding a passkey named displayName to the user's account.
func BeginPasskeyRegistration(c *gin.Context, user *entities.User, displayName string) (string, *protocol.CredentialCreation, *errors.RstError) {
	taken, err := passkeyNameTaken(c.Request.Context(), user.ID, displayName)
	if err != nil {
		return "", nil, passkeyError(c, err)
	}
	if taken {
		return "", nil, ErrDuplicateFidoDisplayName
	}
	state, options, err := passkeys.BeginRegistration(c.Request.Context(), user.ID.String(), displayName, displayName, nil)
	if err != nil {
		return "", nil, passkeyError(c, err)
	}
	return state, options, nil
}

// FinishPasskeyRegistration stores the passkey the user's authenticator created for state.
func FinishPasskeyRegistration(c *gin.Context, user *entities.User, state string, response *protocol.ParsedCredentialCreationData) *errors.RstError {
	rec, err := passkeys.FinishRegistration(c.Request.Context(), state, user.ID.String(), response)
	if err != nil {
		return passkeyError(c, err)
	}
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventFido2Registered, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true, Details: map[string]any{"display_name": rec.DisplayName}})
	return nil
}

func DeleteFido2Login(c *gin.Context, user *entities.User, userID uuid.UUID, displayName string) *errors.RstError {
	if res := db.DB.WithContext(c.Request.Context()).Where("user_id = ? AND display_name = ?", userID, displayName).Delete(&entities.Fido2Login{}); res.Error != nil {
		return errors.NewDBErrorFromError(res.Error)
	}
	logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventFido2Removed, UserID: &user.ID, Email: user.Email, IPAddress: c.ClientIP(), Success: true, Details: map[string]any{"display_name": displayName}})

	return nil
}

// BeginPasskeyLogin starts a sign-in with any passkey of this site.
func BeginPasskeyLogin(c *gin.Context) (string, *protocol.CredentialAssertion, *errors.RstError) {
	state, options, err := passkeys.BeginDiscoverableLogin(c.Request.Context())
	if err != nil {
		return "", nil, passkeyError(c, err)
	}
	return state, options, nil
}

// LoginWithPasskey signs in with the passkey assertion for state. A user-verified passkey counts
// as both factors, so accounts with TOTP need no code. The user ID comes back whenever the
// passkey was valid, so a not yet activated account can be offered a new activation mail.
func LoginWithPasskey(c *gin.Context, state string, response *protocol.ParsedCredentialAssertionData) (*TokenPair, uuid.UUID, *errors.RstError) {
	ctx := c.Request.Context()
	result, err := passkeys.FinishDiscoverableLogin(ctx, state, response)
	if err == nil && !result.UserVerified {
		// octanox requires user verification, so this only guards the MFA shortcut below.
		err = protocol.ErrVerification
	}
	if err != nil {
		rstErr := passkeyError(c, err)
		if rstErr != ErrServer {
			logging.LogSecurityEvent(logging.SecurityEvent{EventType: logging.EventFido2LoginFailed, IPAddress: c.ClientIP(), UserAgent: c.Request.UserAgent(), Success: false, ErrorReason: err.Error()})
		}
		return nil, uuid.Nil, rstErr
	}
	userID, err := uuid.Parse(result.Subject)
	if err != nil {
		return nil, uuid.Nil, passkeyError(c, err)
	}

	outcome, err := loginPipeline.Complete(ctx, noxauth.PrimaryResult{
		Subject:             result.Subject,
		Method:              passkeyMethod,
		SessionType:         entities.SessionTypeBrowser,
		AMR:                 []string{"hwk", "mfa"},
		ClientIP:            c.ClientIP(),
		UserAgent:           c.Request.UserAgent(),
		RefreshTTL:          browserSessionTTL,
		MFAAlreadySatisfied: true,
	})
	if err != nil {
		return nil, userID, noxError(c, err, ErrInvalidCredentials)
	}
	pair, rstErr := tokenPairFrom(outcome.Tokens)
	return pair, userID, rstErr
}

// passkeyError maps an error of the octanox passkey service to the answer the website knows.
func passkeyError(c *gin.Context, err error) *errors.RstError {
	var protocolErr *protocol.Error
	switch {
	case stdErrors.Is(err, noxauth.ErrCredentialCloned):
		if stdErrors.Unwrap(err) != nil {
			// The passkey could not be disabled.
			_ = c.Error(err)
		}
		return ErrPasskeyCloned
	case stdErrors.Is(err, noxauth.ErrStateInvalid), stdErrors.Is(err, noxwebauthn.ErrSubjectMismatch):
		return ErrInvalidState
	case stdErrors.Is(err, noxwebauthn.ErrInvalidUserHandle), stdErrors.Is(err, noxwebauthn.ErrNoCredentials):
		return ErrInvalidUserHandle
	case stdErrors.Is(err, errPasskeyNameTaken):
		return ErrDuplicateFidoDisplayName
	case stdErrors.Is(err, noxwebauthn.ErrCredentialAlreadyExists), stdErrors.As(err, &protocolErr):
		return ErrInvalidFido2Ceremony
	}
	_ = c.Error(err)
	return ErrServer
}

// resolvePasskeyUserHandle reads the user handle a passkey signs in with: 16 raw UUID bytes for
// passkeys registered on octanox, or "<user id>:<passkey name>" for the ones from before, which
// then also names the passkey.
func resolvePasskeyUserHandle(ctx context.Context, raw []byte) (string, string, error) {
	if subject, _, err := noxwebauthn.UUIDHandleResolver(ctx, raw); err == nil {
		return subject, "", nil
	}
	id, name, ok := strings.Cut(string(raw), ":")
	userID, err := uuid.Parse(id)
	if !ok || name == "" || err != nil {
		return "", "", noxwebauthn.ErrInvalidUserHandle
	}
	return userID.String(), name, nil
}

func passkeyNameTaken(ctx context.Context, userID uuid.UUID, displayName string) (bool, error) {
	var count int64
	if err := db.DB.WithContext(ctx).Model(&entities.Fido2Login{}).Where("user_id = ? AND display_name = ?", userID, displayName).Count(&count).Error; err != nil {
		return false, fmt.Errorf("look up passkey name: %w", err)
	}
	return count > 0, nil
}

// passkeyStore keeps passkeys in fido2_logins, one row per user and passkey name. data holds the
// SecretBox-encrypted credential JSON ("fenc:", as before octanox).
type passkeyStore struct{}

var _ noxwebauthn.Store = passkeyStore{}

func (passkeyStore) HasCredentialIDHash(ctx context.Context, credIDHash string) (bool, error) {
	var count int64
	if err := db.DB.WithContext(ctx).Model(&entities.Fido2Login{}).Where("credential_id_hash = ?", credIDHash).Count(&count).Error; err != nil {
		return false, fmt.Errorf("look up passkey credential: %w", err)
	}
	return count > 0, nil
}

// CreateCredential only inserts: a passkey never replaces another one.
func (s passkeyStore) CreateCredential(ctx context.Context, rec noxwebauthn.CredentialRecord) error {
	userID, err := uuid.Parse(rec.Subject)
	if err != nil {
		return fmt.Errorf("store passkey: %w", err)
	}
	hash := rec.CredentialIDHash
	login := &entities.Fido2Login{
		UserID:           userID,
		DisplayName:      rec.DisplayName,
		Name:             rec.DisplayName,
		Data:             rec.EncryptedData,
		CredentialIDHash: &hash,
		SignCount:        rec.SignCount,
		Algorithm:        rec.Algorithm,
	}
	insertErr := db.DB.WithContext(ctx).Create(login).Error
	if insertErr == nil {
		return nil
	}
	// Tell which of the unique keys a concurrent registration took first.
	if taken, err := passkeyNameTaken(ctx, userID, rec.DisplayName); err == nil && taken {
		return errPasskeyNameTaken
	}
	if exists, err := s.HasCredentialIDHash(ctx, hash); err == nil && exists {
		return noxwebauthn.ErrCredentialAlreadyExists
	}
	return fmt.Errorf("store passkey: %w", insertErr)
}

// LoadCredentialsForAssertion returns all passkeys of the user, or only the named one for a
// handle from before octanox.
func (passkeyStore) LoadCredentialsForAssertion(ctx context.Context, subject, legacyHint string) ([]noxwebauthn.CredentialRecord, error) {
	userID, err := uuid.Parse(subject)
	if err != nil {
		return nil, nil
	}
	query := db.DB.WithContext(ctx).Where("user_id = ?", userID)
	if legacyHint != "" {
		query = query.Where("display_name = ?", legacyHint)
	}
	var logins []entities.Fido2Login
	if err := query.Find(&logins).Error; err != nil {
		return nil, fmt.Errorf("load passkeys: %w", err)
	}
	records := make([]noxwebauthn.CredentialRecord, 0, len(logins))
	for _, login := range logins {
		rec := noxwebauthn.CredentialRecord{
			Subject:       subject,
			DisplayName:   login.DisplayName,
			EncryptedData: login.Data,
			SignCount:     login.SignCount,
			Algorithm:     login.Algorithm,
			Disabled:      login.Disabled,
		}
		if login.CredentialIDHash != nil {
			rec.CredentialIDHash = *login.CredentialIDHash
		}
		records = append(records, rec)
	}
	return records, nil
}

// UpdateCredentialAfterAssertion stores the new signature counter. It only moves the counter
// forward (authenticators without one always send 0), so of two sign-ins with the same counter
// only one succeeds, and never on a passkey disabled meanwhile. It also fills credential_id_hash
// on rows the startup backfill missed.
func (passkeyStore) UpdateCredentialAfterAssertion(ctx context.Context, rec noxwebauthn.CredentialRecord) error {
	query := sameCredential(ctx, rec).Where("disabled = ?", false)
	if rec.SignCount > 0 {
		query = query.Where("sign_count < ?", rec.SignCount)
	} else {
		// A counter-less sign-in must not reset a counter another sign-in has just advanced.
		query = query.Where("sign_count = 0")
	}
	res := query.Updates(map[string]any{"data": rec.EncryptedData, "sign_count": rec.SignCount, "credential_id_hash": rec.CredentialIDHash})
	if res.Error != nil {
		return fmt.Errorf("update passkey: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return noxwebauthn.ErrNoCredentials
	}
	return nil
}

func (passkeyStore) DisableCredential(ctx context.Context, rec noxwebauthn.CredentialRecord) error {
	if err := sameCredential(ctx, rec).Update("disabled", true).Error; err != nil {
		return fmt.Errorf("disable passkey: %w", err)
	}
	return nil
}

// sameCredential selects the row rec was loaded from: by name, and by credential hash so a passkey
// registered under the same name after the load is never touched. Rows from before the hash
// backfill have none yet.
func sameCredential(ctx context.Context, rec noxwebauthn.CredentialRecord) *gorm.DB {
	return db.DB.WithContext(ctx).Model(&entities.Fido2Login{}).
		Where("user_id = ? AND display_name = ?", rec.Subject, rec.DisplayName).
		Where("credential_id_hash = ? OR credential_id_hash IS NULL", rec.CredentialIDHash)
}

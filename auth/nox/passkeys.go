package nox

import (
	"context"
	"encoding/json"
	"fmt"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/util"

	"github.com/go-webauthn/webauthn/webauthn"
	noxwebauthn "github.com/sevenitynet/octanox/auth/webauthn"
	"gorm.io/gorm"
)

var log = logging.Logger{Package: "auth-nox"}

// BackfillPasskeyHashes sets credential_id_hash and sign_count on passkeys that lack them, so
// octanox can find a passkey by its credential ID. It only touches rows whose hash is still
// NULL, so it is safe to run on every start and on several instances at once. A row that cannot
// be read is logged and left for the next start.
func BackfillPasskeyHashes(ctx context.Context, db *gorm.DB) error {
	var logins []entities.Fido2Login
	if err := db.WithContext(ctx).Where("credential_id_hash IS NULL").Find(&logins).Error; err != nil {
		return fmt.Errorf("load passkeys without credential hash: %w", err)
	}

	filled := 0
	for _, login := range logins {
		cred, err := decodeStoredCredential(login.Data)
		if err != nil {
			log.Printf("Skipping passkey of user %s: %v", login.UserID, err)
			continue
		}
		res := db.WithContext(ctx).Model(&entities.Fido2Login{}).
			Where("user_id = ? AND display_name = ? AND data = ? AND credential_id_hash IS NULL", login.UserID, login.DisplayName, login.Data).
			Updates(map[string]any{
				"credential_id_hash": noxwebauthn.HashCredentialID(cred.ID),
				"sign_count":         cred.Authenticator.SignCount,
			})
		if res.Error != nil {
			log.Printf("Skipping passkey of user %s: %v", login.UserID, res.Error)
			continue
		}
		filled += int(res.RowsAffected)
	}
	if len(logins) > 0 {
		log.Printf("Passkey credential hashes: %d of %d filled", filled, len(logins))
	}
	return nil
}

// decodeStoredCredential reads a credential the way octanox will: decrypt, then encoding/json.
func decodeStoredCredential(data string) (*webauthn.Credential, error) {
	plain, err := util.FidoDecryptString(data)
	if err != nil {
		return nil, fmt.Errorf("decrypt credential: %w", err)
	}
	var cred webauthn.Credential
	if err := json.Unmarshal([]byte(plain), &cred); err != nil {
		return nil, fmt.Errorf("decode credential: %w", err)
	}
	if len(cred.ID) == 0 {
		return nil, fmt.Errorf("decode credential: empty credential ID")
	}
	return &cred, nil
}

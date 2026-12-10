package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationOctanoxAuthColumnsID = "20261210_001_octanox_auth_columns"

// The columns octanox's session and passkey stores need. Passkey credential hashes are filled
// by the startup backfill (auth/nox), which also covers passkeys registered after this ran.
var migrationOctanoxAuthColumns = Migration{
	ID:       migrationOctanoxAuthColumnsID,
	Desc:     "Add session AMR, previous refresh token hash and passkey credential columns",
	Requires: []string{"refresh_tokens", "fido2_logins"},
	Up: func(db *gorm.DB) error {
		for _, add := range []struct {
			model   any
			columns []string
			indexes []string
		}{
			{&entities.RefreshToken{}, []string{"AMR", "PreviousTokenHash"}, []string{"PreviousTokenHash"}},
			{&entities.Fido2Login{}, []string{"CredentialIDHash", "SignCount", "Algorithm", "Disabled"}, []string{"CredentialIDHash"}},
		} {
			for _, column := range add.columns {
				if db.Migrator().HasColumn(add.model, column) {
					continue
				}
				if err := db.Migrator().AddColumn(add.model, column); err != nil {
					return err
				}
			}
			for _, index := range add.indexes {
				if db.Migrator().HasIndex(add.model, index) {
					continue
				}
				if err := db.Migrator().CreateIndex(add.model, index); err != nil {
					return err
				}
			}
		}
		return nil
	},
}

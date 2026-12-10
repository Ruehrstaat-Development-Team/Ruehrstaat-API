package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationAPITokenSHA512ID = "20261210_003_api_token_sha512"

// API tokens are looked up by their SHA-512. Existing tokens get it on their next use, after
// one check of their bcrypt hash (auth/token.go).
var migrationAPITokenSHA512 = Migration{
	ID:       migrationAPITokenSHA512ID,
	Desc:     "Add the API token SHA-512 column",
	Requires: []string{"api_tokens"},
	Up: func(db *gorm.DB) error {
		if !db.Migrator().HasColumn(&entities.ApiToken{}, "TokenSHA512") {
			if err := db.Migrator().AddColumn(&entities.ApiToken{}, "TokenSHA512"); err != nil {
				return err
			}
		}
		if !db.Migrator().HasIndex(&entities.ApiToken{}, "TokenSHA512") {
			return db.Migrator().CreateIndex(&entities.ApiToken{}, "TokenSHA512")
		}
		return nil
	},
}

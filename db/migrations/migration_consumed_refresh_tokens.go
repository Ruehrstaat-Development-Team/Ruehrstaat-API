package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationConsumedRefreshTokensID = "20261210_002_consumed_refresh_tokens"

// Every refresh token a rotation replaced, so a replay is caught however many rotations later.
var migrationConsumedRefreshTokens = Migration{
	ID:       migrationConsumedRefreshTokensID,
	Desc:     "Create the consumed refresh token table",
	Requires: []string{"refresh_tokens"},
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.ConsumedRefreshToken{})
	},
}

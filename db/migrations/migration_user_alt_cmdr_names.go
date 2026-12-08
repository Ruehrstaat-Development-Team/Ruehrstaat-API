package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationUserAltCmdrNamesID = "20261208_009_user_alt_cmdr_names"

// The other Elite accounts a user plays, so the desktop app uploads their journals too.
var migrationUserAltCmdrNames = Migration{
	ID:       migrationUserAltCmdrNamesID,
	Desc:     "Add the other commander names to users",
	Requires: []string{"users"},
	Up: func(db *gorm.DB) error {
		if db.Migrator().HasColumn(&entities.User{}, "AltCmdrNames") {
			return nil
		}
		return db.Migrator().AddColumn(&entities.User{}, "AltCmdrNames")
	},
}

package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationCommanderCargoPerCommanderID = "20261209_011_commander_cargo_per_commander"

// Ship cargo was kept per account, so switching to another Elite account replaced the cargo the
// first commander's ship still held. Now each commander has a row. The old rows don't say whose
// ship they were, so they go; the next Cargo.json of each commander brings its cargo back.
var migrationCommanderCargoPerCommander = Migration{
	ID:       migrationCommanderCargoPerCommanderID,
	Desc:     "Keep ship cargo per commander instead of per account",
	Requires: []string{"commander_cargo"},
	Up: func(db *gorm.DB) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Migrator().DropTable(&entities.CommanderCargo{}); err != nil {
				return err
			}
			return tx.Migrator().CreateTable(&entities.CommanderCargo{})
		})
	},
}

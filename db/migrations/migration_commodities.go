package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationCommoditiesID = "20261208_001_commodities"

// The rows are written at every startup (commodity.Sync), so a list update needs no migration.
var migrationCommodities = Migration{
	ID:   migrationCommoditiesID,
	Desc: "Create the commodity list",
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.Commodity{})
	},
}

package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationInfoTablesID = "20261206_003_info_tables"

var migrationInfoTables = Migration{
	ID:   migrationInfoTablesID,
	Desc: "Create the information database tables",
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.InfoDocument{}, &entities.InfoBlock{}, &entities.InfoLink{})
	},
}

package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationColonisationID = "20261208_002_colonisation"

var migrationColonisation = Migration{
	ID:       migrationColonisationID,
	Desc:     "Create the colonisation tables and the carrier cargo ledger",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		if err := addCarrierColumns(db, "CargoSince", "CargoCountedAt"); err != nil {
			return err
		}
		return db.AutoMigrate(colonisationTables...)
	},
}

var colonisationTables = []any{
	&entities.ConstructionSite{},
	&entities.ColonisationProject{},
	&entities.ColonisationProjectResource{},
	&entities.ColonisationParticipant{},
	&entities.ColonisationProjectCarrier{},
	&entities.CarrierCargo{},
	&entities.CommanderCargo{},
}

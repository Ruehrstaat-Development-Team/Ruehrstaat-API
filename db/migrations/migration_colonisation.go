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

// The project tables are the logistics tables since migrationLogistics; a fresh database gets
// them in their current shape here.
var colonisationTables = []any{
	&entities.ConstructionSite{},
	&entities.LogisticsOperation{},
	&entities.OperationTarget{},
	&entities.OperationParticipant{},
	&entities.OperationCarrier{},
	&entities.CarrierCargo{},
	&entities.CommanderCargo{},
}

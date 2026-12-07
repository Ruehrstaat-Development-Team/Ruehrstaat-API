package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationCarrierJournalTimesID = "20261207_001_carrier_journal_times"

var migrationCarrierJournalTimes = Migration{
	ID:       migrationCarrierJournalTimesID,
	Desc:     "Add the journal times a carrier's location and services are known from",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		return addCarrierColumns(db, "LocationSince", "ServicesSince")
	},
}

const migrationCarrierMarketID = "20261207_002_carrier_market"

var migrationCarrierMarket = Migration{
	ID:       migrationCarrierMarketID,
	Desc:     "Add the carrier's commodity market as commanders saw it",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		return addCarrierColumns(db, "MarketOrders", "MarketSince", "MarketUpdated")
	},
}

const migrationCarrierTelemetryTimesID = "20261208_003_carrier_telemetry_times"

var migrationCarrierTelemetryTimes = Migration{
	ID:       migrationCarrierTelemetryTimesID,
	Desc:     "Add the journal times a carrier's fuel and bank are known from",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		return addCarrierColumns(db, "FuelSince", "FinanceSince")
	},
}

const migrationCarrierTritiumReserveID = "20261208_005_carrier_tritium_reserve"

var migrationCarrierTritiumReserve = Migration{
	ID:       migrationCarrierTritiumReserveID,
	Desc:     "Add whether the owner keeps the tritium in a carrier's hold as reserve fuel",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		return addCarrierColumns(db, "TritiumReserve")
	},
}

const migrationCarrierSpaceUsageID = "20261208_004_carrier_space_usage"

var migrationCarrierSpaceUsage = Migration{
	ID:       migrationCarrierSpaceUsageID,
	Desc:     "Add how a carrier's capacity is used besides cargo",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		return addCarrierColumns(db, "ServicesSpace", "ShipPacksSpace", "ModulePacksSpace", "CargoReserved")
	},
}

func addCarrierColumns(db *gorm.DB, fields ...string) error {
	for _, field := range fields {
		if db.Migrator().HasColumn(&entities.Carrier{}, field) {
			continue
		}
		if err := db.Migrator().AddColumn(&entities.Carrier{}, field); err != nil {
			return err
		}
	}
	return nil
}

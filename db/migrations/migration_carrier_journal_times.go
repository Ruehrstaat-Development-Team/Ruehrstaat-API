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

package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationTimetablesID = "20261211_001_timetables"

// Carrier timetables imported from spansh, their stops and notices, and the jump samples
// their times are predicted from.
var migrationTimetables = Migration{
	ID:       migrationTimetablesID,
	Desc:     "Create the carrier timetable tables",
	Requires: []string{"carriers"},
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.CarrierRoute{}, &entities.CarrierRouteStop{}, &entities.CarrierRouteNotice{}, &entities.CarrierJumpSample{})
	},
}

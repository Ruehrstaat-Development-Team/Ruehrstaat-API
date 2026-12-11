package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationLogisticsCarrierRoutesID = "20261211_002_logistics_carrier_routes"

// A logistics operation's carrier can link its timetable.
var migrationLogisticsCarrierRoutes = Migration{
	ID:       migrationLogisticsCarrierRoutesID,
	Desc:     "Link logistics carriers to their timetables",
	Requires: []string{"logistics_operation_carriers", "carrier_routes"},
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.OperationCarrier{})
	},
}

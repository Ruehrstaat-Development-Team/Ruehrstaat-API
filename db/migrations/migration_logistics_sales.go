package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationLogisticsSalesID = "20261208_007_logistics_sales"

// Sales at an operation's destination count as delivered, and the destination's market is
// remembered once a sale there showed it. A carrier's space for an operation follows the game
// from now on: carriers follow their stored cargo between carrier management visits, and the
// space an operation's carrier row holds is only the owner's limit. The rows so far held the
// free space when the carrier joined, not a limit, so they are cleared.
var migrationLogisticsSales = Migration{
	ID:       migrationLogisticsSalesID,
	Desc:     "Store sales at logistics destinations; carrier space for operations follows the game",
	Requires: []string{"logistics_operations", "carriers"},
	Up: func(db *gorm.DB) error {
		if err := db.AutoMigrate(&entities.Carrier{}, &entities.LogisticsOperation{}, &entities.OperationCarrier{}, &entities.LogisticsSale{}); err != nil {
			return err
		}
		return db.Model(&entities.OperationCarrier{}).Where("space IS NOT NULL").Update("space", nil).Error
	},
}

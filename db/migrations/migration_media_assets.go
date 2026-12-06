package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationMediaAssetsID = "20261206_002_media_assets"

var migrationMediaAssets = Migration{
	ID:   migrationMediaAssetsID,
	Desc: "Create the table of uploaded images",
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.MediaAsset{})
	},
}

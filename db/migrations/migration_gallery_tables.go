package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationGalleryTablesID = "20261206_004_gallery_tables"

var migrationGalleryTables = Migration{
	ID:       migrationGalleryTablesID,
	Desc:     "Create the gallery tables",
	Requires: []string{"media_assets"},
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.GalleryAlbum{}, &entities.GalleryImage{})
	},
}

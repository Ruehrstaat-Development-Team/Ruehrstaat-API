package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationUserEditorRoleID = "20261206_001_user_editor_role"

var migrationUserEditorRole = Migration{
	ID:       migrationUserEditorRoleID,
	Desc:     "Add the editor role flag to users",
	Requires: []string{"users"},
	Up: func(db *gorm.DB) error {
		if db.Migrator().HasColumn(&entities.User{}, "IsEditor") {
			return nil
		}
		return db.Migrator().AddColumn(&entities.User{}, "IsEditor")
	},
}

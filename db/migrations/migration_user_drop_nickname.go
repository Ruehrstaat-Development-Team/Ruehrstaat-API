package migrations

import (
	"gorm.io/gorm"
)

const migrationUserDropNicknameID = "20261208_010_user_drop_nickname"

// The CMDR name is an account's only name now. Accounts registered without one keep their
// nickname as CMDR name, so nobody ends up nameless when the column goes.
var migrationUserDropNickname = Migration{
	ID:       migrationUserDropNicknameID,
	Desc:     "Drop the nickname from users, keeping it as CMDR name where none was set",
	Requires: []string{"users"},
	Up: func(db *gorm.DB) error {
		if !db.Migrator().HasColumn("users", "nickname") {
			return nil
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("UPDATE users SET cmdr_name = TRIM(nickname) WHERE TRIM(COALESCE(cmdr_name, '')) = '' AND TRIM(COALESCE(nickname, '')) <> ''").Error; err != nil {
				return err
			}
			return tx.Migrator().DropColumn("users", "nickname")
		})
	},
}

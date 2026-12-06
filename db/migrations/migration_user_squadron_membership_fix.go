package migrations

import "gorm.io/gorm"

const migrationUserSquadronMembershipFixID = "20261206_005_user_squadron_membership_fix"

// Users registered before the BeforeSave fix were marked as members without a rank.
var migrationUserSquadronMembershipFix = Migration{
	ID:       migrationUserSquadronMembershipFixID,
	Desc:     "Derive squadron membership from the rank for existing users",
	Requires: []string{"users"},
	Up: func(db *gorm.DB) error {
		return db.Exec("UPDATE users SET is_squadron_member = (squadron_rank IS NOT NULL AND squadron_rank <> 'none' AND squadron_rank <> '')").Error
	},
}

package migrations

import (
	"ruehrstaat-backend/db/entities"

	"gorm.io/gorm"
)

const migrationCommunityGoalsID = "20261208_008_community_goals"

// Community goals as the members' desktop apps report them, each member's part in them, and
// the goal a community goal operation delivers to.
var migrationCommunityGoals = Migration{
	ID:       migrationCommunityGoalsID,
	Desc:     "Store community goals and link logistics operations to them",
	Requires: []string{"logistics_operations"},
	Up: func(db *gorm.DB) error {
		return db.AutoMigrate(&entities.LogisticsOperation{}, &entities.CommunityGoal{}, &entities.CommunityGoalPlayer{})
	},
}

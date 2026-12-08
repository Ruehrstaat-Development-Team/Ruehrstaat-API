package logistics

import (
	"net/http"
	"strings"
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/logistics"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type goalDto struct {
	ID           int64  `json:"id" binding:"required,min=1"` // the game's CGID
	Title        string `json:"title" binding:"max=200"`
	System       string `json:"system" binding:"max=128"`
	Station      string `json:"station" binding:"max=128"`
	Expiry       string `json:"expiry" binding:"max=40"` // RFC 3339; empty when unknown
	Complete     bool   `json:"complete"`
	Total        int64  `json:"total" binding:"min=0"`
	Contributors int64  `json:"contributors" binding:"min=0"`
	TopTier      string `json:"topTier" binding:"max=32"`
	TierReached  string `json:"tierReached" binding:"max=32"`
	// The commander's part.
	Contribution int64 `json:"contribution" binding:"min=0"`
	Percentile   int64 `json:"percentile" binding:"min=0,max=100"`
	TopRankSize  int64 `json:"topRankSize" binding:"min=0"`
	InTopRank    bool  `json:"inTopRank"`
	Bonus        int64 `json:"bonus" binding:"min=0"`
}

type goalsDto struct {
	Timestamp *time.Time `json:"timestamp" binding:"required"`
	Goals     []goalDto  `json:"goals" binding:"required,min=1,max=30,dive"`
}

// goalSummary is a community goal for the picker: the operations delivering to it, and the
// viewer's part in it.
type goalSummary struct {
	logistics.GoalView
	Operations []logistics.OperationRef  `json:"operations"`
	Mine       *logistics.GoalPlayerView `json:"mine"`
}

// PUT /logistics/connector/goals: the community goals the commander joined, as the game showed
// them (CommunityGoal). A goal's figures and the commander's part are replaced by newer
// reports only. A running community goal operation without a goal whose destination is the
// goal's station by name gets linked to it.
func connectorGoals(c *gin.Context) {
	user, ok := connectorUser(c)
	if !ok {
		return
	}
	dto := goalsDto{}
	if !bindJSON(c, &dto) {
		return
	}
	at := journalTime(dto.Timestamp, time.Now())

	var notify []uuid.UUID
	err := db.DB.Transaction(func(tx *gorm.DB) error {
		var changed []int64
		for _, g := range dto.Goals {
			goal := entities.CommunityGoal{
				ID: g.ID, Title: strings.TrimSpace(g.Title), System: strings.TrimSpace(g.System), Station: strings.TrimSpace(g.Station),
				Complete: g.Complete, Total: g.Total, Contributors: g.Contributors, TopTier: g.TopTier, TierReached: g.TierReached, SeenAt: at,
			}
			if expiry, err := time.Parse(time.RFC3339, g.Expiry); err == nil {
				expiry = expiry.UTC()
				goal.Expiry = &expiry
			}
			saved := tx.Clauses(newerWins("community_goals", []string{"id"},
				"title", "system", "station", "expiry", "complete", "total", "contributors", "top_tier", "tier_reached", "seen_at")).Create(&goal)
			if saved.Error != nil {
				return saved.Error
			}
			player := entities.CommunityGoalPlayer{
				GoalID: g.ID, UserID: user.ID, Contribution: g.Contribution, Percentile: g.Percentile,
				TopRankSize: g.TopRankSize, InTopRank: g.InTopRank, Bonus: g.Bonus, SeenAt: at,
			}
			mine := tx.Clauses(newerWins("community_goal_players", []string{"goal_id", "user_id"},
				"contribution", "percentile", "top_rank_size", "in_top_rank", "bonus", "seen_at")).Create(&player)
			if mine.Error != nil {
				return mine.Error
			}
			if saved.RowsAffected > 0 || mine.RowsAffected > 0 {
				changed = append(changed, g.ID)
			}
			linked, err := linkGoal(tx, goal)
			if err != nil {
				return err
			}
			notify = append(notify, linked...)
		}
		if len(changed) > 0 {
			var ids []uuid.UUID
			if err := tx.Model(&entities.LogisticsOperation{}).Where("goal_id IN ? AND status = ?", changed, entities.OperationActive).Pluck("id", &ids).Error; err != nil {
				return err
			}
			notify = append(notify, ids...)
		}
		return nil
	})
	if err != nil {
		internal(c, err)
		return
	}
	if len(notify) > 0 {
		logistics.Notify(c.Request.Context(), notify...)
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// newerWins inserts a row, or replaces the stored one's columns when the row's seen_at is newer.
func newerWins(table string, key []string, columns ...string) clause.OnConflict {
	keys := make([]clause.Column, 0, len(key))
	for _, k := range key {
		keys = append(keys, clause.Column{Name: k})
	}
	return clause.OnConflict{
		Columns:   keys,
		DoUpdates: clause.AssignmentColumns(columns),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: table + ".seen_at < excluded.seen_at"}}},
	}
}

// linkGoal links the running community goal operations without a goal whose destination is the
// goal's station by name, and returns them. They take the goal's end unless they have one.
func linkGoal(tx *gorm.DB, goal entities.CommunityGoal) ([]uuid.UUID, error) {
	if goal.Station == "" || goal.Complete {
		return nil, nil
	}
	var candidates []entities.LogisticsOperation
	if err := tx.Select("id", "station", "system").
		Where("type = ? AND status = ? AND goal_id IS NULL AND station <> ''", entities.OperationCommunityGoal, entities.OperationActive).
		Find(&candidates).Error; err != nil {
		return nil, err
	}
	var linked []uuid.UUID
	for _, op := range candidates {
		if !namedDestination(op, goal.Station, goal.System) {
			continue
		}
		// The goal's end becomes the operation's, unless one was typed in.
		update := tx.Model(&entities.LogisticsOperation{}).Where("id = ? AND goal_id IS NULL", op.ID).
			Updates(map[string]any{"goal_id": goal.ID, "window_end": gorm.Expr("COALESCE(window_end, ?)", goal.Expiry)})
		if update.Error != nil {
			return nil, update.Error
		}
		if update.RowsAffected > 0 {
			linked = append(linked, op.ID)
		}
	}
	return linked, nil
}

// findGoal loads a reported community goal for an operation to deliver to.
func findGoal(tx *gorm.DB, id int64) (*entities.CommunityGoal, *errors.RstError, error) {
	goal := &entities.CommunityGoal{}
	if err := tx.Where("id = ?", id).First(goal).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, logistics.ErrGoalNotFound, nil
		}
		return nil, nil, err
	}
	return goal, nil, nil
}

// GET /logistics/goals: the community goals members' apps reported in the last 30 days, the
// running ones first by their end.
func listGoals(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	var goals []entities.CommunityGoal
	if err := db.DB.Where("seen_at > ?", time.Now().AddDate(0, 0, -30)).
		Order("complete").Order("expiry IS NULL").Order("expiry").Limit(50).Find(&goals).Error; err != nil {
		internal(c, err)
		return
	}
	ids := make([]int64, 0, len(goals))
	for _, g := range goals {
		ids = append(ids, g.ID)
	}
	var operations []entities.LogisticsOperation
	var mine []entities.CommunityGoalPlayer
	if len(ids) > 0 {
		if err := db.DB.Select("id", "name", "goal_id").Where("goal_id IN ? AND status <> ?", ids, entities.OperationArchived).Find(&operations).Error; err != nil {
			internal(c, err)
			return
		}
		if err := db.DB.Where("goal_id IN ? AND user_id = ?", ids, user.ID).Find(&mine).Error; err != nil {
			internal(c, err)
			return
		}
	}
	out := make([]goalSummary, 0, len(goals))
	for _, g := range goals {
		summary := goalSummary{GoalView: logistics.NewGoalView(g), Operations: []logistics.OperationRef{}}
		for _, op := range operations {
			if op.GoalID != nil && *op.GoalID == g.ID {
				summary.Operations = append(summary.Operations, logistics.OperationRef{ID: op.ID, Name: op.Name})
			}
		}
		for _, p := range mine {
			if p.GoalID == g.ID {
				summary.Mine = &logistics.GoalPlayerView{
					Contribution: p.Contribution, Percentile: p.Percentile, TopRankSize: p.TopRankSize, InTopRank: p.InTopRank, Bonus: p.Bonus, SeenAt: p.SeenAt,
				}
			}
		}
		out = append(out, summary)
	}
	c.JSON(http.StatusOK, out)
}

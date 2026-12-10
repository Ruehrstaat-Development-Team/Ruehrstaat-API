package timetable

import (
	"context"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/live"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BoardKey is what the departures board subscribes to: every timetable change notifies it.
var BoardKey = uuid.MustParse("6c1f3e0a-5b8e-4d1e-9a7c-0b0a2d000001")

// NotifyRoutes tells the pages of these timetables, and the board, to look again.
func NotifyRoutes(ctx context.Context, ids ...uuid.UUID) {
	if len(ids) == 0 {
		return
	}
	live.Notify(ctx, append(ids, BoardKey)...)
}

// NotifyCarrier notifies the timetables showing the carrier: where it is or goes changed.
func NotifyCarrier(ctx context.Context, tx *gorm.DB, carrierID uuid.UUID) {
	var ids []uuid.UUID
	if err := tx.WithContext(ctx).Model(&entities.CarrierRoute{}).
		Where("carrier_id = ? AND (status = ? OR (status = ? AND ended_at > ?))", carrierID, entities.RouteActive, entities.RouteDone, time.Now().Add(-BoardKeepsDone)).
		Pluck("id", &ids).Error; err != nil {
		log.Println("find timetables to notify:", err)
		return
	}
	NotifyRoutes(ctx, ids...)
}

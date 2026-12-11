package logistics

import (
	"context"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/services/live"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Live updates: pages watching an operation subscribe through services/live under the
// operation's ID, and every write that can change an operation's numbers notifies after it is
// committed. These names stay so the logistics code reads as before.

var log = logging.Logger{Package: "services/logistics"}

// Bridged reports whether notices go through Redis.
func Bridged() bool { return live.Bridged() }

// Closing is closed when the server shuts down, so open streams end instead of holding the
// shutdown up.
func Closing() <-chan struct{} { return live.Closing() }

// Close ends every open stream.
func Close() { live.Close() }

// Subscribe returns a channel that receives a value whenever the operation may have changed,
// and a function to stop. Signals don't queue: one pending signal means "look again".
func Subscribe(operation uuid.UUID) (<-chan struct{}, func()) { return live.Subscribe(operation) }

// StartBridge listens on the Redis channel until ctx ends. Without Redis notices stay local.
func StartBridge(ctx context.Context) { live.StartBridge(ctx) }

// Notify tells everyone watching these operations to look again.
func Notify(ctx context.Context, operations ...uuid.UUID) { live.Notify(ctx, operations...) }

// NotifySite notifies the operations linked to a construction site.
func NotifySite(ctx context.Context, tx *gorm.DB, marketID int64) {
	notifyWhere(ctx, tx.Model(&entities.LogisticsOperation{}).Where("site_market_id = ?", marketID), "id")
}

// NotifyCarrier notifies the operations a carrier is in: its cargo, place, orders or space
// changed.
func NotifyCarrier(ctx context.Context, tx *gorm.DB, carrierID uuid.UUID) {
	notifyWhere(ctx, tx.Model(&entities.OperationCarrier{}).Where("carrier_id = ?", carrierID), "operation_id")
}

// NotifyRoutes notifies the operations whose carriers link one of these timetables.
func NotifyRoutes(ctx context.Context, tx *gorm.DB, routeIDs ...uuid.UUID) {
	if len(routeIDs) == 0 {
		return
	}
	notifyWhere(ctx, tx.Model(&entities.OperationCarrier{}).Where("route_id IN ?", routeIDs), "operation_id")
}

// NotifyUser notifies the operations a commander takes part in.
func NotifyUser(ctx context.Context, tx *gorm.DB, userID uuid.UUID) {
	notifyWhere(ctx, tx.Model(&entities.OperationParticipant{}).Where("user_id = ?", userID), "operation_id")
}

func notifyWhere(ctx context.Context, query *gorm.DB, column string) {
	var ids []uuid.UUID
	if err := query.WithContext(ctx).Pluck(column, &ids).Error; err != nil {
		log.Println("find operations to notify:", err)
		return
	}
	Notify(ctx, ids...)
}

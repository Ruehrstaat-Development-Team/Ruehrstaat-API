package logistics

import (
	"context"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/live"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// A scheduled jump puts the carrier at its target from the departure on, without another upload:
// whoever plotted it may have switched to another commander, and nobody may be docked to report
// the arrival. Nothing is written at that moment, so the operations' pages are told here.

// departureTick is how often the watcher looks for jumps that have just departed.
const departureTick = 5 * time.Second

// CarrierListener is told that a carrier changed (as NotifyCarrier is).
type CarrierListener func(ctx context.Context, tx *gorm.DB, carrierID uuid.UUID)

// alsoNotify are told of departures besides the operations (the timetables).
var alsoNotify []CarrierListener

// StartDepartureWatch notifies the operations of every carrier whose scheduled jump departs,
// and the listeners given, until Close. Each API instance runs one; a second notice only
// reloads a page once more.
func StartDepartureWatch(database *gorm.DB, also ...CarrierListener) {
	alsoNotify = also
	go func() {
		ticker := time.NewTicker(departureTick)
		defer ticker.Stop()
		since := time.Now()
		for {
			select {
			case <-live.Closing():
				return
			case <-ticker.C:
				since = notifyDepartures(database, since, time.Now())
			}
		}
	}()
}

// notifyDepartures notifies the carriers that departed in (since, now] and returns where the
// next look starts. On an error the same window is tried again.
func notifyDepartures(database *gorm.DB, since, now time.Time) time.Time {
	ctx, cancel := context.WithTimeout(context.Background(), departureTick)
	defer cancel()
	var ids []uuid.UUID
	if err := database.WithContext(ctx).Model(&entities.Carrier{}).
		Where("location_since > ? AND location_since <= ?", since, now).
		Pluck("id", &ids).Error; err != nil {
		log.Println("find departed carriers:", err)
		return since
	}
	for _, id := range ids {
		NotifyCarrier(ctx, database, id)
		for _, listener := range alsoNotify {
			listener(ctx, database, id)
		}
	}
	return now
}

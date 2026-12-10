package timetable

import (
	"context"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/live"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Nobody uploads anything when an owner forgets to plot, so a watcher notices it: every minute
// it sets or clears the late-plot notice of the active timetables, and once an hour it prunes
// old jump samples.

const watchTick = time.Minute

// StartWatch runs the watcher until the server shuts down.
func StartWatch(database *gorm.DB) {
	go func() {
		ticker := time.NewTicker(watchTick)
		defer ticker.Stop()
		var pruned time.Time
		for {
			select {
			case <-live.Closing():
				return
			case now := <-ticker.C:
				CheckLatePlots(database, now)
				if now.Sub(pruned) >= time.Hour {
					if err := PruneSamples(database, now); err != nil {
						log.Println("prune jump samples:", err)
					}
					pruned = now
				}
			}
		}
	}()
}

// CheckLatePlots sets the late-plot notice of the active timetables whose next jump is late,
// and clears it where it isn't any more.
func CheckLatePlots(database *gorm.DB, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), watchTick)
	defer cancel()
	tx := database.WithContext(ctx)
	var routes []entities.CarrierRoute
	if err := tx.Where("status = ?", entities.RouteActive).Find(&routes).Error; err != nil {
		log.Println("find active timetables:", err)
		return
	}
	if len(routes) == 0 {
		return
	}
	p, err := LoadPredictor(tx, now)
	if err != nil {
		log.Println("load jump samples:", err)
		return
	}
	var changed []uuid.UUID
	for _, r := range routes {
		stops, err := loadStops(tx, r.ID)
		if err != nil || len(stops) < 2 {
			continue
		}
		sched := Compute(r.DepartAt, modelStops(stops), p, r.CarrierID)
		var did bool
		if sched.Position.LatePlot && !sched.Done {
			did, err = setAutoNotice(tx, r.ID, CodeLatePlot, sched.Position.Stop, "", now)
		} else {
			did, err = clearAutoNotices(tx, r.ID, now, CodeLatePlot)
		}
		if err != nil {
			log.Println("late-plot notice:", err)
			continue
		}
		if did {
			changed = append(changed, r.ID)
		}
	}
	NotifyRoutes(ctx, changed...)
}

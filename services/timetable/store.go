package timetable

import (
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Routes stay on the departures board this long after they ended.
const BoardKeepsDone = 24 * time.Hour

// loadStops reads a route's stops in order.
func loadStops(tx *gorm.DB, routeID uuid.UUID) ([]entities.CarrierRouteStop, error) {
	var stops []entities.CarrierRouteStop
	err := tx.Where("route_id = ?", routeID).Order("position ASC").Find(&stops).Error
	return stops, err
}

// lockRoute reads a route under a row lock, with its stops.
func lockRoute(tx *gorm.DB, query string, args ...any) (*entities.CarrierRoute, []entities.CarrierRouteStop, error) {
	var routes []entities.CarrierRoute
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(query, args...).Order("created_at DESC").Limit(1).Find(&routes).Error; err != nil {
		return nil, nil, err
	}
	if len(routes) == 0 {
		return nil, nil, nil
	}
	stops, err := loadStops(tx, routes[0].ID)
	return &routes[0], stops, err
}

// LockRoute reads a route by ID under a row lock; nil if there is none.
func LockRoute(tx *gorm.DB, id uuid.UUID) (*entities.CarrierRoute, []entities.CarrierRouteStop, error) {
	return lockRoute(tx, "id = ?", id)
}

// lockActiveRoute reads the carrier's active route under a row lock; nil if it has none.
func lockActiveRoute(tx *gorm.DB, carrierID uuid.UUID) (*entities.CarrierRoute, []entities.CarrierRouteStop, error) {
	return lockRoute(tx, "carrier_id = ? AND status = ?", carrierID, entities.RouteActive)
}

// modelStops is what the time model needs of the stops.
func modelStops(stops []entities.CarrierRouteStop) []Stop {
	out := make([]Stop, len(stops))
	for i, s := range stops {
		out[i] = Stop{
			Layover:     s.Layover,
			DepartAt:    s.DepartAt,
			PlannedStay: time.Duration(s.PlannedStay) * time.Second,
			ArrivedAt:   s.ArrivedAt,
			Skipped:     s.Skipped,
			Sighted:     s.Sighted,
		}
	}
	return out
}

// Progress is the last stop the journal has the carrier at or jumping to (0 at the start).
func Progress(stops []entities.CarrierRouteStop) int {
	k := 0
	for i, s := range stops {
		if s.ArrivedAt != nil || s.Skipped || s.Sighted {
			k = i
		}
	}
	return k
}

// pendingJump reports whether the carrier's latest jump on the route is still to depart.
func pendingJump(stops []entities.CarrierRouteStop, now time.Time) bool {
	k := Progress(stops)
	return stops[k].ArrivedAt != nil && stops[k].ArrivedAt.After(now)
}

// FirstEditable is the first stop whose plan the owner may still change: the stop the carrier
// stands at (its departure is still to come), or the one it is jumping to.
func FirstEditable(stops []entities.CarrierRouteStop) int {
	return max(Progress(stops), 1)
}

// DepartureLocked: once the carrier jumped away from the start (or plotted that jump), the
// route's departure is what the journal says.
func DepartureLocked(stops []entities.CarrierRouteStop) bool {
	return Progress(stops) > 0
}

// Replan predicts the planned stays of the stops not reached yet, from the plan as it is now.
func Replan(tx *gorm.DB, route *entities.CarrierRoute, stops []entities.CarrierRouteStop, p *Predictor) error {
	from := Progress(stops) + 1
	stays := PlanStays(route.DepartAt, modelStops(stops), p, route.CarrierID, from)
	for i := from; i < len(stops); i++ {
		stay := int(stays[i] / time.Second)
		if stops[i].PlannedStay == stay {
			continue
		}
		stops[i].PlannedStay = stay
		if err := tx.Model(&entities.CarrierRouteStop{}).Where("route_id = ? AND position = ?", route.ID, i).
			Update("planned_stay", stay).Error; err != nil {
			return err
		}
	}
	return nil
}

// saveProgress writes what the journal changed about the stops from position from on.
func saveProgress(tx *gorm.DB, stops []entities.CarrierRouteStop, changed map[int]bool) error {
	for i := range changed {
		s := stops[i]
		if err := tx.Model(&entities.CarrierRouteStop{}).Where("route_id = ? AND position = ?", s.RouteID, s.Position).
			Updates(map[string]any{"arrived_at": s.ArrivedAt, "skipped": s.Skipped, "sighted": s.Sighted}).Error; err != nil {
			return err
		}
	}
	return nil
}

// setStatus moves a route to status; ended is when it ended (nil for active).
func setStatus(tx *gorm.DB, route *entities.CarrierRoute, status entities.RouteStatus, ended *time.Time) error {
	route.Status, route.EndedAt = status, ended
	return tx.Model(&entities.CarrierRoute{}).Where("id = ?", route.ID).
		Updates(map[string]any{"status": status, "ended_at": ended, "updated_at": time.Now().UTC()}).Error
}

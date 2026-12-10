package timetable

import (
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/galaxy"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The connector's carrier writes move the carrier's active route on. They run in the carrier
// write's transaction, under the carrier's row lock, so one carrier's uploads apply in order.

// Jump is a jump the carrier's owner plotted, as the connector reports it.
type Jump struct {
	// The target system and its id64, from newer desktop apps.
	System        string
	SystemAddress int64
	// The target body, or the system when the journal named none.
	Body string
	// When it was plotted (the journal line's time); nil from older desktop apps.
	RequestedAt *time.Time
	DepartsAt   time.Time
}

func (j Jump) target() string {
	if j.System != "" {
		return j.System
	}
	return j.Body
}

// matches reports whether the jump goes to stop: by id64 when both have one, else by name.
func (j Jump) matches(stop entities.CarrierRouteStop) bool {
	if j.SystemAddress != 0 && stop.SystemAddress != 0 {
		return j.SystemAddress == stop.SystemAddress
	}
	if j.System != "" {
		return galaxy.SameName(j.System, stop.Name)
	}
	return galaxy.InSystem(j.Body, stop.Name)
}

// ApplyJump records the jump's sample and moves the carrier's active route on: the stop the
// jump goes to is reached at its departure, the stops in between are skipped. It returns the
// route it changed, if any.
func ApplyJump(tx *gorm.DB, carrierID uuid.UUID, jump Jump, now time.Time) (*uuid.UUID, error) {
	var countdown time.Duration
	if jump.RequestedAt != nil {
		var err error
		if countdown, _, err = RecordJump(tx, carrierID, *jump.RequestedAt, jump.DepartsAt); err != nil {
			return nil, err
		}
	}
	route, stops, err := lockActiveRoute(tx, carrierID)
	if err != nil || route == nil {
		return nil, err
	}
	departs := jump.DepartsAt.UTC()
	k := Progress(stops)
	// The same jump again (a replayed journal line).
	if a := stops[k].ArrivedAt; a != nil && a.Equal(departs) && jump.matches(stops[k]) {
		return nil, nil
	}

	target := -1
	for i := k + 1; i < len(stops); i++ {
		if jump.matches(stops[i]) {
			target = i
			break
		}
	}
	if target < 0 {
		if _, err := setAutoNotice(tx, route.ID, CodeOffRoute, k, jump.target(), now); err != nil {
			return nil, err
		}
		if _, err := clearAutoNotices(tx, route.ID, now, CodeLatePlot, CodeJumpCancelled); err != nil {
			return nil, err
		}
		return &route.ID, nil
	}

	changed := map[int]bool{}
	for i := k + 1; i < target; i++ {
		stops[i].ArrivedAt, stops[i].Skipped, stops[i].Sighted = nil, true, false
		changed[i] = true
	}
	stops[target].ArrivedAt, stops[target].Skipped, stops[target].Sighted = &departs, false, false
	changed[target] = true
	if err := saveProgress(tx, stops, changed); err != nil {
		return nil, err
	}
	if target == len(stops)-1 {
		if err := setStatus(tx, route, entities.RouteDone, &departs); err != nil {
			return nil, err
		}
	}
	if _, err := clearAutoNotices(tx, route.ID, now, CodeLatePlot, CodeJumpCancelled, CodeOffRoute); err != nil {
		return nil, err
	}
	if countdown > 0 {
		p, err := LoadPredictor(tx, now)
		if err != nil {
			return nil, err
		}
		if countdown >= p.Base()+HighLoadMargin {
			_, err = setAutoNotice(tx, route.ID, CodeServerLoad, k, "", now)
		} else {
			_, err = clearAutoNotices(tx, route.ID, now, CodeServerLoad)
		}
		if err != nil {
			return nil, err
		}
	}
	return &route.ID, nil
}

// ApplyCancel takes back the carrier's jump that hadn't departed at cancelledAt. It returns
// the route it changed, if any.
func ApplyCancel(tx *gorm.DB, carrierID uuid.UUID, cancelledAt, now time.Time) (*uuid.UUID, error) {
	cancelledAt = cancelledAt.UTC()
	if err := CancelJump(tx, carrierID, cancelledAt); err != nil {
		return nil, err
	}
	// The last jump may have ended the route.
	route, stops, err := lockRoute(tx, "carrier_id = ? AND (status = ? OR (status = ? AND ended_at > ?))",
		carrierID, entities.RouteActive, entities.RouteDone, cancelledAt)
	if err != nil || route == nil {
		return nil, err
	}
	changed := map[int]bool{}
	for i := range stops {
		if a := stops[i].ArrivedAt; a != nil && a.After(cancelledAt) && !stops[i].Sighted {
			stops[i].ArrivedAt, stops[i].Sighted = nil, false
			changed[i] = true
		}
	}
	// The stops that jump would have skipped are ahead again.
	k := Progress(stops)
	for i := k + 1; i < len(stops); i++ {
		if stops[i].Skipped {
			stops[i].Skipped = false
			changed[i] = true
		}
	}
	if err := saveProgress(tx, stops, changed); err != nil {
		return nil, err
	}
	offRoute, err := clearAutoNotices(tx, route.ID, now, CodeOffRoute)
	if err != nil {
		return nil, err
	}
	if len(changed) == 0 && !offRoute {
		return nil, nil
	}
	if route.Status == entities.RouteDone {
		if err := setStatus(tx, route, entities.RouteActive, nil); err != nil {
			return nil, err
		}
	}
	if _, err := setAutoNotice(tx, route.ID, CodeJumpCancelled, k, "", now); err != nil {
		return nil, err
	}
	return &route.ID, nil
}

// ApplySighting moves the carrier's active route on when a journal sees the carrier in a system
// further along it than the jumps on record (the owner's app was off). It returns the route it
// changed, if any.
func ApplySighting(tx *gorm.DB, carrierID uuid.UUID, system string, at, now time.Time) (*uuid.UUID, error) {
	route, stops, err := lockActiveRoute(tx, carrierID)
	if err != nil || route == nil {
		return nil, err
	}
	at = at.UTC()
	k := Progress(stops)
	if a := stops[k].ArrivedAt; a != nil && a.After(at) {
		// A jump on record departs after this sighting.
		return nil, nil
	}
	target := -1
	for i := k + 1; i < len(stops); i++ {
		if galaxy.SameName(system, stops[i].Name) {
			target = i
			break
		}
	}
	if target < 0 {
		return nil, nil
	}
	changed := map[int]bool{}
	for i := k + 1; i < target; i++ {
		stops[i].ArrivedAt, stops[i].Skipped, stops[i].Sighted = nil, true, false
		changed[i] = true
	}
	stops[target].ArrivedAt, stops[target].Skipped, stops[target].Sighted = &at, false, true
	changed[target] = true
	if err := saveProgress(tx, stops, changed); err != nil {
		return nil, err
	}
	if target == len(stops)-1 {
		if err := setStatus(tx, route, entities.RouteDone, &at); err != nil {
			return nil, err
		}
	}
	if _, err := clearAutoNotices(tx, route.ID, now, CodeLatePlot, CodeOffRoute); err != nil {
		return nil, err
	}
	return &route.ID, nil
}

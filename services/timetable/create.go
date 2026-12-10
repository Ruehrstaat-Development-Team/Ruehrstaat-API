package timetable

import (
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Create stores a route spansh plotted as the carrier's active timetable. A route the carrier
// had active until now is replaced. It returns the new route and the replaced one's ID.
func Create(tx *gorm.DB, carrierID uuid.UUID, plotted *Route, name string, departAt *time.Time, by uuid.UUID, now time.Time) (*entities.CarrierRoute, *uuid.UUID, error) {
	var replaced *uuid.UUID
	old, _, err := lockActiveRoute(tx, carrierID)
	if err != nil {
		return nil, nil, err
	}
	if old != nil {
		ended := now.UTC()
		if err := setStatus(tx, old, entities.RouteReplaced, &ended); err != nil {
			return nil, nil, err
		}
		replaced = &old.ID
	}

	distance, jumps, tritium := plotted.Totals()
	route := &entities.CarrierRoute{
		ID:          uuid.New(),
		CarrierID:   carrierID,
		Name:        name,
		SpanshJob:   plotted.Job,
		Status:      entities.RouteActive,
		DepartAt:    utc(departAt),
		Distance:    distance,
		Jumps:       jumps,
		TritiumUsed: tritium,
		CreatedByID: by,
		CreatedAt:   now.UTC(),
		UpdatedAt:   now.UTC(),
	}
	if err := tx.Create(route).Error; err != nil {
		return nil, nil, err
	}
	stops := make([]entities.CarrierRouteStop, len(plotted.Stops))
	for i, s := range plotted.Stops {
		stops[i] = entities.CarrierRouteStop{
			RouteID:               route.ID,
			Position:              i,
			Name:                  s.Name,
			SystemAddress:         s.SystemAddress,
			X:                     s.X,
			Y:                     s.Y,
			Z:                     s.Z,
			Distance:              s.Distance,
			DistanceToDestination: s.DistanceToDestination,
			FuelUsed:              s.FuelUsed,
			FuelInTank:            s.FuelInTank,
			MustRestock:           s.MustRestock,
			RestockAmount:         s.RestockAmount,
			Waypoint:              s.Waypoint,
			IcyRing:               s.IcyRing,
			Pristine:              s.Pristine,
			TritiumInMarket:       s.TritiumInMarket,
		}
	}
	p, err := LoadPredictor(tx, now)
	if err != nil {
		return nil, nil, err
	}
	stays := PlanStays(route.DepartAt, modelStops(stops), p, carrierID, 1)
	for i := range stops {
		stops[i].PlannedStay = int(stays[i] / time.Second)
	}
	if err := tx.CreateInBatches(stops, 200).Error; err != nil {
		return nil, nil, err
	}
	return route, replaced, nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC().Truncate(time.Second)
	return &u
}

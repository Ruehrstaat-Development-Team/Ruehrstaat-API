package timetable

import (
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"
)

func TestOffRouteTrustsTheJumpUntilSomethingNewer(t *testing.T) {
	stops := []entities.CarrierRouteStop{{Name: "Sowiio"}, {Name: "Wregoe NV-T b46-0", ArrivedAt: at(0)}, {Name: "Wregoe ZR-I d10-6", ArrivedAt: at(cycle)}}
	pos := Position{Stop: 2}
	carrier := func(location string, since *time.Time) *entities.Carrier {
		return &entities.Carrier{CurrentLocation: location, LocationSince: since}
	}

	// Recorded where it jumped from, before the jump: the jump counts as made.
	if got := offRoute(carrier("Wregoe NV-T b46-0", at(-time.Minute)), stops, pos); got != nil {
		t.Fatalf("location from before the jump = %q, want on the route", *got)
	}
	if got := offRoute(carrier("Wregoe NV-T b46-0", nil), stops, pos); got != nil {
		t.Fatalf("location without a time = %q, want on the route", *got)
	}
	// Recorded somewhere else after it arrived: off the route.
	if got := offRoute(carrier("Colonia", at(cycle+time.Minute)), stops, pos); got == nil || *got != "Colonia" {
		t.Fatalf("location after the jump = %v, want Colonia", got)
	}
	// Recorded where the route has it.
	if got := offRoute(carrier("Wregoe ZR-I d10-6 A 1", at(cycle+time.Minute)), stops, pos); got != nil {
		t.Fatalf("at the stop = %q, want on the route", *got)
	}
	// Before the first jump the start has no arrival: elsewhere is still off the route.
	if got := offRoute(carrier("Colonia", at(-time.Hour)), stops, Position{Stop: 0}); got == nil {
		t.Fatal("away from the start before leaving = on the route, want off it")
	}
}

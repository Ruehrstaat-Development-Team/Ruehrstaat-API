package timetable

import (
	"context"
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	"ruehrstaat-backend/errors"
)

// A real result for Sowiio → HD 102897 (refuelling there) → HIP 58832: spansh lists HD 102897
// twice and counts the distance left per leg.
func TestParseJoinsTheLegsOfARoute(t *testing.T) {
	data, err := os.ReadFile("testdata/spansh_waypoint.json")
	if err != nil {
		t.Fatal(err)
	}
	route, rstErr := ParseSpansh(data)
	if rstErr != nil {
		t.Fatal(rstErr.Message())
	}
	distance, jumps, _ := route.Totals()
	if jumps != 16 || len(route.Stops) != 17 {
		t.Fatalf("jumps = %d, stops = %d", jumps, len(route.Stops))
	}
	var waypoints []int
	for i, stop := range route.Stops {
		if stop.Waypoint {
			waypoints = append(waypoints, i)
		}
		if i > 0 && stop.Distance <= 0 {
			t.Fatalf("stop %d (%s) is no jump away from the one before", i, stop.Name)
		}
		if i > 0 && stop.DistanceToDestination >= route.Stops[i-1].DistanceToDestination {
			t.Fatalf("stop %d (%s) is no closer to the end: %.0f ly after %.0f ly", i, stop.Name, stop.DistanceToDestination, route.Stops[i-1].DistanceToDestination)
		}
	}
	if !slices.Equal(waypoints, []int{7}) {
		t.Fatalf("waypoints = %v", waypoints)
	}
	at := route.Stops[7]
	if at.Name != "HD 102897" || math.Round(at.Distance) != 462 || at.FuelUsed != 91 || !at.MustRestock || at.RestockAmount != 706 || at.FuelInTank != 706 {
		t.Fatalf("waypoint = %+v", at)
	}
	if left := route.Stops[0].DistanceToDestination; left > distance || left < 5700 {
		t.Fatalf("%.0f ly left at the start of a route of %.0f ly", left, distance)
	}
	if end := route.Stops[16]; end.Name != "HIP 58832" || end.DistanceToDestination != 0 {
		t.Fatalf("end = %+v", end)
	}
}

func TestParseRefusesARouteThatStaysPut(t *testing.T) {
	for _, jumps := range []string{`{"name":"Sol"}`, `{"name":"Sol"},{"name":"Sol"}`} {
		if _, err := ParseSpansh([]byte(`{"status":"ok","state":"completed","result":{"jumps":[` + jumps + `]}}`)); err != ErrInvalidRoute {
			t.Fatalf("%s: %v", jumps, err)
		}
	}
	if _, err := ParseSpansh([]byte(`{"status":"error","state":"failed"}`)); err != ErrNoRoute {
		t.Fatalf("a failed job: %v", err)
	}
}

func TestPlotSystems(t *testing.T) {
	got, err := PlotSystems([]string{" sowiio ", "HIP  58832", "Sowiio"})
	if err != nil || !slices.Equal(got, []string{"sowiio", "HIP 58832", "Sowiio"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, names := range [][]string{nil, {"Sol"}, {"Sol", " "}, {"Sol", "sol"}, {"Sol", strings.Repeat("x", 129)}, make([]string, 21)} {
		if _, err := PlotSystems(names); err != ErrInvalidSystems {
			t.Fatalf("%q: %v", names, err)
		}
	}
}

func TestSystemAt(t *testing.T) {
	defer func(f func(context.Context, string) ([]string, *errors.RstError)) { SearchSystems = f }(SearchSystems)
	asked := 0
	SearchSystems = func(_ context.Context, text string) ([]string, *errors.RstError) {
		asked++
		found := []string{}
		for _, system := range []string{"HIP 588", "HIP 58832", "Sowiio"} {
			if strings.HasPrefix(strings.ToLower(system), strings.ToLower(text)) {
				found = append(found, system)
			}
		}
		return found, nil
	}
	for location, want := range map[string]string{
		"Sowiio":                "Sowiio",
		"sowiio ABC 1 a":        "Sowiio",
		"HIP 58832":             "HIP 58832",
		"HIP 58832 5":           "HIP 58832",
		"Earth":                 "",
		"ICZ CB-W b2-7 5 a":     "ICZ CB-W b2-7",
		"Wregoe ZR-I d10-6":     "Wregoe ZR-I d10-6",
		"Clookia EG-Y g0 A 1":   "Clookia EG-Y g0",
		"Col 285 Sector AB-C d": "",
	} {
		if got, err := SystemAt(context.Background(), location); err != nil || got != want {
			t.Errorf("%q lies in %q (%v), want %q", location, got, err, want)
		}
	}
	asked = 0
	if _, err := SystemAt(context.Background(), "ICZ CB-W b2-7 5 a"); err != nil || asked != 0 {
		t.Errorf("a generated name asked spansh %d times", asked)
	}
}

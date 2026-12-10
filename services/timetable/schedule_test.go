package timetable

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// t0 is the planned departure; without samples a cycle is 5 minutes turnaround and 15 minutes
// countdown, the 20 minutes every ordinary stop is planned with here.
var t0 = time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)

const cycle = 20 * time.Minute

func at(d time.Duration) *time.Time { t := t0.Add(d); return &t }

// route has five stops: the start, an ordinary stop, a layover, another ordinary stop, the end.
func route(layoverDepartAt *time.Time) []Stop {
	stops := []Stop{{}, {PlannedStay: cycle}, {PlannedStay: cycle, Layover: true, DepartAt: layoverDepartAt}, {PlannedStay: cycle}, {}}
	return stops
}

func compute(stops []Stop, now time.Time) Schedule {
	return Compute(timePtr(t0), stops, NewPredictor(nil, now), uuid.New())
}

func sameTime(t *testing.T, what string, got *time.Time, want time.Duration) {
	t.Helper()
	if got == nil || !got.Equal(t0.Add(want)) {
		t.Fatalf("%s = %v, want t0+%v", what, got, want)
	}
}

func minutes(t *testing.T, what string, got *int, want int) {
	t.Helper()
	if got == nil || *got != want {
		if got == nil {
			t.Fatalf("%s = nil, want %d", what, want)
		}
		t.Fatalf("%s = %d, want %d", what, *got, want)
	}
}

func TestPlanWithLayover(t *testing.T) {
	s := compute(route(at(10*time.Hour)), t0.Add(-time.Hour))
	sameTime(t, "departure", s.Stops[0].Planned.Departure, 0)
	sameTime(t, "arrival 1", s.Stops[1].Planned.Arrival, 0)
	sameTime(t, "departure 1", s.Stops[1].Planned.Departure, cycle)
	sameTime(t, "layover arrival", s.Stops[2].Planned.Arrival, cycle)
	sameTime(t, "layover departure", s.Stops[2].Planned.Departure, 10*time.Hour)
	sameTime(t, "arrival 3", s.Stops[3].Planned.Arrival, 10*time.Hour)
	sameTime(t, "arrival at the end", s.Stops[4].Planned.Arrival, 10*time.Hour+cycle)
	// Before the departure the forecast is the plan.
	sameTime(t, "forecast at the end", s.Stops[4].Forecast.Arrival, 10*time.Hour+cycle)
	minutes(t, "delay at the end", s.Stops[4].ArrivalDelay, 0)
	if s.Position.Stop != 0 || s.Position.Pending != nil || s.Stops[0].State != StateCurrent || s.Stops[1].State != StateNext {
		t.Fatalf("position = %+v, states %s %s", s.Position, s.Stops[0].State, s.Stops[1].State)
	}
}

func TestOpenDeparturesPlanOffsets(t *testing.T) {
	s := compute(route(nil), t0.Add(-time.Hour))
	if s.Stops[2].Planned.Departure != nil || s.Stops[3].Planned.Arrival != nil {
		t.Fatalf("open layover has clock times: %+v", s.Stops[3].Planned)
	}
	if p := s.Stops[3].Planned; *p.Anchor != 2 || *p.ArrivalOffset != 0 || *p.DepartureOffset != int(cycle.Seconds()) {
		t.Fatalf("after the layover = %+v", p)
	}
	if !s.Stops[3].Unknown || !s.Stops[4].Unknown || s.Stops[1].Unknown {
		t.Fatalf("unknown flags: %v %v %v", s.Stops[1].Unknown, s.Stops[3].Unknown, s.Stops[4].Unknown)
	}
	// Without a planned departure everything counts from the start.
	open := Compute(nil, route(at(10*time.Hour)), NewPredictor(nil, t0), uuid.New())
	if p := open.Stops[1].Planned; *p.Anchor != 0 || *p.DepartureOffset != int(cycle.Seconds()) {
		t.Fatalf("open start = %+v", p)
	}
	if !open.Stops[0].Unknown || open.Position.NextDeparture != nil {
		t.Fatalf("open start forecast: %+v", open.Position)
	}
	// The layover's own time anchors the rest again.
	sameTime(t, "after the open start", open.Stops[3].Planned.Arrival, 10*time.Hour)
}

func TestLayoverAbsorbsDelay(t *testing.T) {
	stops := route(at(10 * time.Hour))
	stops[1].ArrivedAt = at(40 * time.Minute) // the first jump left 40 minutes late
	s := compute(stops, t0.Add(45*time.Minute))
	minutes(t, "arrival delay at 1", s.Stops[1].ArrivalDelay, 40)
	minutes(t, "departure delay at 1", s.Stops[1].DepartureDelay, 40)
	minutes(t, "arrival delay at the layover", s.Stops[2].ArrivalDelay, 40)
	minutes(t, "departure delay at the layover", s.Stops[2].DepartureDelay, 0)
	minutes(t, "delay at the end", s.Stops[4].ArrivalDelay, 0)
	if !s.Stops[2].Shortened || s.Stops[2].NoStay {
		t.Fatalf("layover flags: shortened %v, no stay %v", s.Stops[2].Shortened, s.Stops[2].NoStay)
	}
	sameTime(t, "actual departure from the start", s.Stops[0].Actual.Departure, 40*time.Minute)
	if s.Position.Stop != 1 || s.Stops[0].State != StatePassed || s.Stops[1].State != StateCurrent {
		t.Fatalf("position %+v", s.Position)
	}
	minutes(t, "position delay", s.Position.Delay, 40)
}

func TestLongDelayEatsTheLayover(t *testing.T) {
	stops := route(at(3 * time.Hour))
	stops[1].ArrivedAt = at(2*time.Hour + 45*time.Minute)
	s := compute(stops, t0.Add(2*time.Hour+46*time.Minute))
	// Plot at arrival + 5, depart 15 later: 3:05; at the layover plot 3:10, leave 3:25.
	sameTime(t, "arrival at the layover", s.Stops[2].Forecast.Arrival, 3*time.Hour+5*time.Minute)
	sameTime(t, "departure from the layover", s.Stops[2].Forecast.Departure, 3*time.Hour+25*time.Minute)
	if !s.Stops[2].NoStay {
		t.Fatal("the layover should be dropped")
	}
	minutes(t, "delay leaving the layover", s.Stops[2].DepartureDelay, 25)
	minutes(t, "delay at the end", s.Stops[4].ArrivalDelay, 25)
	if Band(s.Stops[1].ArrivalDelay) != "very-late" || Band(s.Stops[4].ArrivalDelay) != "late" {
		t.Fatalf("bands %s %s", Band(s.Stops[1].ArrivalDelay), Band(s.Stops[4].ArrivalDelay))
	}
}

func TestPendingJump(t *testing.T) {
	now := t0.Add(-5 * time.Minute)
	stops := route(at(10 * time.Hour))
	stops[1].ArrivedAt = timePtr(now.Add(12 * time.Minute))
	s := compute(stops, now)
	if s.Position.Stop != 0 || s.Position.Pending == nil || *s.Position.Pending != 1 {
		t.Fatalf("position = %+v", s.Position)
	}
	sameTime(t, "departs", s.Position.Departs, 7*time.Minute)
	sameTime(t, "forecast departure from the start", s.Stops[0].Forecast.Departure, 7*time.Minute)
	minutes(t, "departure delay", s.Stops[0].DepartureDelay, 7)
	minutes(t, "position delay", s.Position.Delay, 7)
	sameTime(t, "forecast arrival at 1", s.Stops[1].Forecast.Arrival, 7*time.Minute)
	if s.Stops[1].Actual.Arrival != nil || s.Stops[1].State != StateNext {
		t.Fatalf("pending stop counted as reached: %+v", s.Stops[1])
	}
}

func TestLatePlotAndOverdue(t *testing.T) {
	stops := route(at(10 * time.Hour))
	stops[1].ArrivedAt = at(0)
	onTime := compute(stops, t0.Add(10*time.Minute))
	if onTime.Position.LatePlot || onTime.Position.Overdue {
		t.Fatalf("on time = %+v", onTime.Position)
	}
	late := compute(stops, t0.Add(30*time.Minute))
	if !late.Position.LatePlot || late.Position.Overdue {
		t.Fatalf("late = %+v", late.Position)
	}
	// Not plotted: the forecast departure moves with the clock.
	sameTime(t, "late departure", late.Position.NextDeparture, 45*time.Minute)
	minutes(t, "late delay", late.Position.Delay, 25)
	overdue := compute(stops, t0.Add(3*time.Hour+10*time.Minute))
	if !overdue.Position.Overdue || !overdue.Stops[1].Unknown || !overdue.Stops[4].Unknown || overdue.Stops[0].Unknown {
		t.Fatalf("overdue = %+v", overdue.Position)
	}
	minutes(t, "overdue delay", overdue.Position.Delay, 3*60+5)
	// Waiting at a layover for its time is not late.
	waiting := route(at(10 * time.Hour))
	waiting[1].ArrivedAt, waiting[2].ArrivedAt = at(0), at(cycle)
	if w := compute(waiting, t0.Add(5*time.Hour)); w.Position.LatePlot || w.Stops[2].DepartureDelay == nil || *w.Stops[2].DepartureDelay != 0 {
		t.Fatalf("waiting at the layover = %+v", w.Position)
	}
	// A layover without a time is never late.
	open := route(nil)
	open[1].ArrivedAt, open[2].ArrivedAt = at(0), at(cycle)
	if o := compute(open, t0.Add(20*time.Hour)); o.Position.LatePlot || o.Position.Overdue || !o.Stops[2].Unknown {
		t.Fatalf("open layover = %+v", o.Position)
	}
}

func TestSkippedStopsAndDone(t *testing.T) {
	stops := route(at(10 * time.Hour))
	stops[1].Skipped = true
	stops[2].ArrivedAt = at(cycle)
	s := compute(stops, t0.Add(time.Hour))
	if s.Stops[1].Actual.Arrival != nil || s.Stops[1].State != StatePassed {
		t.Fatalf("skipped stop = %+v", s.Stops[1])
	}
	sameTime(t, "departure from the start", s.Stops[0].Actual.Departure, cycle)

	stops[3].ArrivedAt, stops[4].ArrivedAt = at(10*time.Hour), at(10*time.Hour+30*time.Minute)
	done := compute(stops, t0.Add(11*time.Hour))
	if !done.Done || done.Position.Stop != 4 {
		t.Fatalf("done = %+v", done.Position)
	}
	minutes(t, "arrival delay", done.Position.Delay, 10)
}

func TestConflictingLayoverTime(t *testing.T) {
	s := compute(route(at(10*time.Minute)), t0.Add(-time.Hour))
	if !s.Stops[2].Conflict {
		t.Fatal("a layover leaving before it is reached is a conflict")
	}
	sameTime(t, "planned departure", s.Stops[2].Planned.Departure, 2*cycle)
}

func TestBand(t *testing.T) {
	for m, want := range map[int]string{-5: "ok", 0: "ok", 19: "ok", 20: "late", 59: "late", 60: "very-late", 165: "very-late"} {
		if got := Band(&m); got != want {
			t.Errorf("Band(%d) = %s, want %s", m, got, want)
		}
	}
	if Band(nil) != "" {
		t.Error("Band(nil)")
	}
}

func TestPlanStaysFollowThePrediction(t *testing.T) {
	c := uuid.New()
	d := 10 * time.Minute
	var samples []Sample
	for i := range 3 {
		samples = append(samples, Sample{Carrier: c, RequestedAt: t0.Add(-time.Duration(i+1) * time.Minute), Countdown: 25 * time.Minute, Turnaround: &d})
	}
	p := NewPredictor(samples, t0)
	stops := route(at(10 * time.Hour))
	stays := PlanStays(timePtr(t0), stops, p, c, 3)
	if stays[1] != cycle || stays[2] != cycle || stays[3] != 35*time.Minute || stays[4] != 0 {
		t.Fatalf("stays = %v", stays)
	}
}

package timetable

import (
	"math"
	"time"

	"github.com/google/uuid"
)

// The time model. The carrier stays at a system from its arrival until the next jump departs;
// the jump itself counts as instant, so the arrival at a stop is the departure from the stop
// before (a jump's DepartureTime).
//
// Planned (DB's "Soll") is fixed when the owner sets the plan: from the planned departure, each
// ordinary stop is planned to last PlannedStay (the turnaround and countdown predicted then),
// and a layover departs at the time the owner gave it. After a departure nobody set (the start
// or a layover without a time) the plan has no clock times, only offsets from that departure.
//
// Forecast (DB's "Prognose") starts from where the journal last saw the carrier and uses the
// current predictions; a layover with a set time waits for it, so it absorbs delay.

const (
	// A departure this late past when the owner should have plotted is late.
	LatePlotAfter = 20 * time.Minute
	// After this long without a plotted jump the departure is unknown.
	OverdueAfter = 3 * time.Hour
	// Delay bands as the pages colour them.
	LateFrom     = 20 * time.Minute
	VeryLateFrom = time.Hour
)

// Stop is what the time model needs of a stop.
type Stop struct {
	Layover     bool
	DepartAt    *time.Time
	PlannedStay time.Duration
	ArrivedAt   *time.Time
	Skipped     bool
	Sighted     bool
}

// Times are the arrival and departure at a stop. When the plan has no clock time for them,
// the offsets count seconds from the departure at stop Anchor, which nobody has set yet.
type Times struct {
	Arrival         *time.Time `json:"arrival"`
	Departure       *time.Time `json:"departure"`
	ArrivalOffset   *int       `json:"arrivalOffset,omitempty"`
	DepartureOffset *int       `json:"departureOffset,omitempty"`
	Anchor          *int       `json:"anchor,omitempty"`
}

type Actual struct {
	Arrival   *time.Time `json:"arrival"`
	Departure *time.Time `json:"departure"`
}

// Stop states.
const (
	StatePassed   = "passed"
	StateCurrent  = "current"
	StateNext     = "next"
	StateUpcoming = "upcoming"
)

// StopSchedule is one stop's times as a page shows them.
type StopSchedule struct {
	Planned  Times  `json:"planned"`
	Forecast Times  `json:"forecast"`
	Actual   Actual `json:"actual"`
	// Minutes late (negative: early) of the actual or forecast time against the plan.
	ArrivalDelay   *int   `json:"arrivalDelay"`
	DepartureDelay *int   `json:"departureDelay"`
	State          string `json:"state"`
	// A layover the carrier reaches late: it still waits for its departure (shortened), or
	// leaves as soon as it can (no stay).
	Shortened bool `json:"shortened"`
	NoStay    bool `json:"noStay"`
	// The forecast can't say: an open departure lies before it, or the carrier is overdue.
	Unknown bool `json:"unknown"`
	// The owner's layover departure lies before the planned arrival plus one cycle.
	Conflict bool `json:"conflict"`
}

// Position is where the carrier stands on the route.
type Position struct {
	// The last stop it reached (0 before it left).
	Stop int `json:"stop"`
	// The stop a plotted jump goes to, and when that jump departs.
	Pending *int       `json:"pending"`
	Departs *time.Time `json:"departs"`
	// Its next departure as forecast, when no jump is plotted.
	NextDeparture *time.Time `json:"nextDeparture"`
	// The owner hasn't plotted the next jump though they should have (by 20 minutes), or for
	// so long (3 hours) that the departure is unknown.
	LatePlot bool `json:"latePlot"`
	Overdue  bool `json:"overdue"`
	// Minutes the next departure (or the arrival, once done) runs late.
	Delay *int `json:"delay"`
}

type Schedule struct {
	Stops    []StopSchedule `json:"stops"`
	Position Position       `json:"position"`
	Done     bool           `json:"done"`
}

// Typical is the countdown to plan with when the clock time is open.
func (p *Predictor) Typical() time.Duration {
	if p.overall != nil {
		return max(*p.overall, p.base)
	}
	return p.base
}

// PlanStays predicts PlannedStay for the stops from position from on (the ones not reached),
// walking the plan from departAt; stops before from keep theirs.
func PlanStays(departAt *time.Time, stops []Stop, p *Predictor, carrier uuid.UUID, from int) []time.Duration {
	stays := make([]time.Duration, len(stops))
	turn := p.Turnaround(carrier)
	prev := departAt
	for i := range stops {
		stays[i] = stops[i].PlannedStay
		if i == 0 {
			continue
		}
		if i == len(stops)-1 {
			stays[i] = 0
			break
		}
		if i >= from {
			countdown := p.Typical()
			if prev != nil {
				countdown = p.Countdown(prev.Add(turn))
			}
			stays[i] = roundSecond(turn + countdown)
		}
		s := stops[i]
		switch {
		case s.Layover && s.DepartAt != nil:
			dep := *s.DepartAt
			if prev != nil && dep.Before(prev.Add(stays[i])) {
				dep = prev.Add(stays[i])
			}
			prev = &dep
		case s.Layover:
			prev = nil
		case prev != nil:
			dep := prev.Add(stays[i])
			prev = &dep
		}
	}
	return stays
}

func roundSecond(d time.Duration) time.Duration { return d.Round(time.Second) }

// Compute builds the schedule of a route at the predictor's time.
func Compute(departAt *time.Time, stops []Stop, p *Predictor, carrier uuid.UUID) Schedule {
	sched := schedule(departAt, stops, p, carrier)
	sched.tidy()
	return sched
}

// tidy writes the times as pages read them: in UTC, to the second (forecasts carry the
// fractions of the predicted countdowns).
func (s *Schedule) tidy() {
	for i := range s.Stops {
		st := &s.Stops[i]
		for _, t := range []**time.Time{&st.Planned.Arrival, &st.Planned.Departure, &st.Forecast.Arrival, &st.Forecast.Departure, &st.Actual.Arrival, &st.Actual.Departure} {
			*t = tidyTime(*t)
		}
	}
	s.Position.Departs = tidyTime(s.Position.Departs)
	s.Position.NextDeparture = tidyTime(s.Position.NextDeparture)
}

func tidyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	tidy := t.UTC().Round(time.Second)
	return &tidy
}

func schedule(departAt *time.Time, stops []Stop, p *Predictor, carrier uuid.UUID) Schedule {
	n := len(stops)
	out := make([]StopSchedule, n)
	if n == 0 {
		return Schedule{Stops: out}
	}
	now := p.Now()
	plan(departAt, stops, out)

	// Where the carrier is: the last stop it reached by now, and a plotted jump onward.
	k, pending := 0, -1
	for i, s := range stops {
		if s.ArrivedAt != nil && !s.ArrivedAt.After(now) {
			k = i
		}
	}
	for i := k + 1; i < n; i++ {
		if stops[i].ArrivedAt != nil && stops[i].ArrivedAt.After(now) {
			pending = i
			break
		}
	}

	// Actual times: a reached stop was left when the carrier reached the next one. The start
	// counts as reached; it has no arrival.
	last := 0
	for i := 1; i <= k; i++ {
		if stops[i].ArrivedAt == nil || stops[i].Skipped {
			continue
		}
		out[i].Actual.Arrival = timePtr(*stops[i].ArrivedAt)
		out[last].Actual.Departure = timePtr(*stops[i].ArrivedAt)
		last = i
	}

	pos := Position{Stop: k}
	for i := range out {
		switch {
		case i < k:
			out[i].State = StatePassed
		case i == k:
			out[i].State = StateCurrent
		case i == pending || pending < 0 && i == k+1:
			out[i].State = StateNext
		default:
			out[i].State = StateUpcoming
		}
	}

	sched := Schedule{Stops: out}
	if k == n-1 {
		sched.Done = true
		out[k].ArrivalDelay = delay(out[k].Actual.Arrival, out[k].Planned.Arrival)
		pos.Delay = out[k].ArrivalDelay
		sched.Position = pos
		fillDelays(out, 0, k)
		return sched
	}

	turn := p.Turnaround(carrier)
	arrivedK := out[k].Actual.Arrival // nil at the start, which has no arrival

	// The next departure from stop k.
	var dep time.Time
	known := true
	start := k + 1
	if pending >= 0 {
		dep = *stops[pending].ArrivedAt
		pos.Pending = &pending
		pos.Departs = timePtr(dep)
		start = pending
	} else {
		plotAt := now
		if arrivedK != nil && arrivedK.Add(turn).After(now) {
			plotAt = arrivedK.Add(turn)
		}
		earliest := plotAt.Add(p.Countdown(plotAt))
		var due *time.Time
		if k == 0 || stops[k].Layover {
			intended := departAt
			if k > 0 {
				intended = stops[k].DepartAt
			}
			if intended == nil {
				known = false
			} else {
				dep = later(*intended, earliest)
				d := intended.Add(-p.Countdown(*intended))
				if arrivedK != nil && d.Before(arrivedK.Add(turn)) {
					d = arrivedK.Add(turn)
				}
				due = &d
			}
		} else {
			dep = earliest
			if arrivedK != nil {
				d := arrivedK.Add(turn)
				due = &d
			}
		}
		if due != nil {
			pos.LatePlot = !now.Before(due.Add(LatePlotAfter))
			pos.Overdue = !now.Before(due.Add(OverdueAfter))
		}
		if known {
			pos.NextDeparture = timePtr(dep)
		}
	}
	if known {
		out[k].Forecast.Departure = timePtr(dep)
	} else {
		out[k].Unknown = true
	}
	if arrivedK != nil {
		out[k].Forecast.Arrival = timePtr(*arrivedK)
	}

	// Onward from the next stop.
	prev := dep
	for i := start; i < n; i++ {
		if !known {
			out[i].Unknown = true
			continue
		}
		arr := prev
		out[i].Forecast.Arrival = timePtr(arr)
		if i == n-1 {
			break
		}
		s := stops[i]
		plot := arr.Add(turn)
		earliest := plot.Add(p.Countdown(plot))
		switch {
		case s.Layover && s.DepartAt != nil:
			d := later(*s.DepartAt, earliest)
			if d.After(*s.DepartAt) {
				out[i].NoStay = true
			} else if planned := out[i].Planned.Arrival; planned != nil && arr.After(planned.Add(time.Minute)) {
				out[i].Shortened = true
			}
			prev = d
		case s.Layover:
			// Nobody said when it goes on.
			known = false
			continue
		default:
			prev = earliest
		}
		out[i].Forecast.Departure = timePtr(prev)
	}

	if pos.Overdue {
		for i := k; i < n; i++ {
			out[i].Unknown = true
		}
	}
	fillDelays(out, 0, n-1)
	if out[k].DepartureDelay != nil {
		pos.Delay = out[k].DepartureDelay
	} else if pending >= 0 {
		pos.Delay = out[pending].ArrivalDelay
	}
	sched.Position = pos
	return sched
}

// plan fills the planned times.
func plan(departAt *time.Time, stops []Stop, out []StopSchedule) {
	n := len(stops)
	prev := departAt // the departure from the stop before, when the plan has a clock time
	anchor, offset := 0, time.Duration(0)
	if departAt != nil {
		out[0].Planned.Departure = timePtr(*departAt)
	}
	for i := 1; i < n; i++ {
		if prev != nil {
			out[i].Planned.Arrival = timePtr(*prev)
		} else {
			out[i].Planned.ArrivalOffset = seconds(offset)
			out[i].Planned.Anchor = intPtr(anchor)
		}
		if i == n-1 {
			break
		}
		s := stops[i]
		switch {
		case s.Layover && s.DepartAt != nil:
			dep := *s.DepartAt
			if prev != nil && dep.Before(prev.Add(s.PlannedStay)) {
				out[i].Conflict = true
				dep = prev.Add(s.PlannedStay)
			}
			out[i].Planned.Departure = timePtr(dep)
			prev = &dep
		case s.Layover:
			anchor, offset, prev = i, 0, nil
		case prev != nil:
			dep := prev.Add(s.PlannedStay)
			out[i].Planned.Departure = timePtr(dep)
			prev = &dep
		default:
			offset += s.PlannedStay
			out[i].Planned.DepartureOffset = seconds(offset)
			out[i].Planned.Anchor = intPtr(anchor)
		}
	}
}

func fillDelays(out []StopSchedule, from, to int) {
	for i := from; i <= to; i++ {
		arr := out[i].Actual.Arrival
		if arr == nil {
			arr = out[i].Forecast.Arrival
		}
		dep := out[i].Actual.Departure
		if dep == nil {
			dep = out[i].Forecast.Departure
		}
		if out[i].ArrivalDelay == nil {
			out[i].ArrivalDelay = delay(arr, out[i].Planned.Arrival)
		}
		out[i].DepartureDelay = delay(dep, out[i].Planned.Departure)
	}
}

func delay(actual, planned *time.Time) *int {
	if actual == nil || planned == nil {
		return nil
	}
	m := int(math.Round(actual.Sub(*planned).Minutes()))
	return &m
}

// Band is how a page colours a delay: "ok" under 20 minutes late, "late" from 20, "very-late"
// from an hour.
func Band(minutes *int) string {
	switch {
	case minutes == nil:
		return ""
	case time.Duration(*minutes)*time.Minute >= VeryLateFrom:
		return "very-late"
	case time.Duration(*minutes)*time.Minute >= LateFrom:
		return "late"
	}
	return "ok"
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func timePtr(t time.Time) *time.Time { return &t }
func intPtr(i int) *int              { return &i }
func seconds(d time.Duration) *int   { s := int(d / time.Second); return &s }

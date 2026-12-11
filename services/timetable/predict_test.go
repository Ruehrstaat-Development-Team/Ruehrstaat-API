package timetable

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// A Monday evening, UTC.
var monday = time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)

func sample(carrier uuid.UUID, at time.Time, countdown time.Duration) Sample {
	return Sample{Carrier: carrier, RequestedAt: at, Countdown: countdown}
}

func near(t *testing.T, what string, got, want, tolerance time.Duration) {
	t.Helper()
	if diff := got - want; diff < -tolerance || diff > tolerance {
		t.Fatalf("%s = %v, want %v ± %v", what, got, want, tolerance)
	}
}

func TestPredictorWithoutSamples(t *testing.T) {
	p := NewPredictor(nil, monday)
	if p.Countdown(monday) != DefaultCountdown || p.Turnaround(uuid.New()) != DefaultTurnaround || p.Base() != DefaultCountdown || p.HighLoad() {
		t.Fatalf("defaults: countdown %v, turnaround %v, base %v, high %v", p.Countdown(monday), p.Turnaround(uuid.New()), p.Base(), p.HighLoad())
	}
	if _, n, ok := p.Recent(); ok || n != 0 {
		t.Fatalf("recent from nothing: %d %v", n, ok)
	}
}

func TestOneFreakCountdownDoesNotSetTheLoad(t *testing.T) {
	c := uuid.New()
	samples := []Sample{sample(c, monday.Add(-time.Minute), 125*time.Minute)}
	for minutes := 10; minutes <= 110; minutes += 25 {
		samples = append(samples, sample(c, monday.Add(-time.Duration(minutes)*time.Minute), 24*time.Minute))
	}
	recent, n, _ := NewPredictor(samples, monday).Recent()
	if n != 6 || recent != 24*time.Minute {
		t.Fatalf("recent = %v from %d jumps", recent, n)
	}
}

func TestPredictorWeighsRecentJumps(t *testing.T) {
	c := uuid.New()
	p := NewPredictor([]Sample{
		sample(c, monday.Add(-10*time.Minute), 30*time.Minute),
		sample(c, monday.Add(-100*time.Minute), 16*time.Minute),
		// Too old for the recent mean, and a future one that is ignored.
		sample(c, monday.Add(-3*time.Hour), 15*time.Minute),
		sample(c, monday.Add(time.Hour), 60*time.Minute),
	}, monday)
	recent, n, ok := p.Recent()
	if !ok || n != 2 {
		t.Fatalf("recent: %d %v", n, ok)
	}
	// Weights 0.5^(10/30) and 0.5^(100/30): the newer jump outweighs the older one.
	near(t, "recent", recent, 30*time.Minute, time.Second)
	near(t, "countdown now", p.Countdown(monday), recent, time.Second)
	if p.Base() != 15*time.Minute || !p.HighLoad() {
		t.Fatalf("base %v, high load %v", p.Base(), p.HighLoad())
	}
}

func TestPredictorProfileFallsBack(t *testing.T) {
	c := uuid.New()
	var samples []Sample
	// Three Monday evenings a week apart at 20:xx with 25 minutes, and two quiet mornings.
	for week := 1; week <= 3; week++ {
		samples = append(samples, sample(c, monday.Add(-time.Duration(week)*7*24*time.Hour+10*time.Minute), 25*time.Minute))
	}
	samples = append(samples,
		sample(c, monday.Add(-2*24*time.Hour-14*time.Hour), 15*time.Minute),
		sample(c, monday.Add(-3*24*time.Hour-14*time.Hour), 16*time.Minute))
	p := NewPredictor(samples, monday)
	if got := p.Profile(monday.Add(30 * time.Minute)); got != 25*time.Minute {
		t.Fatalf("Monday 20:30 = %v", got)
	}
	// Tuesday 20:00: no week bucket, the hour of the day has three.
	if got := p.Profile(monday.Add(24 * time.Hour)); got != 25*time.Minute {
		t.Fatalf("Tuesday 20:00 = %v", got)
	}
	// Tuesday 05:00: the median of all five.
	if got := p.Profile(monday.Add(9 * time.Hour)); got != 25*time.Minute {
		t.Fatalf("Tuesday 05:00 = %v", got)
	}
	// Samples past the profile window don't count.
	old := NewPredictor([]Sample{sample(c, monday.Add(-ProfileWindow-time.Hour), 40*time.Minute)}, monday)
	if old.Profile(monday) != DefaultCountdown || old.Base() != DefaultCountdown {
		t.Fatalf("old samples counted: %v %v", old.Profile(monday), old.Base())
	}
}

func TestPredictorBlendsTowardsTheProfileAhead(t *testing.T) {
	c := uuid.New()
	samples := []Sample{
		sample(c, monday.Add(-5*time.Minute), 30*time.Minute),
		sample(c, monday.Add(-6*time.Minute), 30*time.Minute),
	}
	// The usual Monday 22:00 is quiet: 16 minutes.
	for week := 1; week <= 3; week++ {
		samples = append(samples, sample(c, monday.Add(2*time.Hour-time.Duration(week)*7*24*time.Hour), 16*time.Minute))
	}
	p := NewPredictor(samples, monday)
	near(t, "in two hours", p.Countdown(monday.Add(2*time.Hour)), 23*time.Minute, time.Second)
	near(t, "in a day", p.Countdown(monday.Add(26*time.Hour)), 16*time.Minute, 30*time.Second)
	// One slow jump doesn't make the base slow; a quicker one than 15 minutes lowers it.
	slow := NewPredictor([]Sample{sample(c, monday.Add(-time.Hour), 35*time.Minute)}, monday)
	if slow.Base() != DefaultCountdown || slow.Countdown(monday.Add(10*time.Hour)) != 35*time.Minute {
		t.Fatalf("slow: base %v, countdown %v", slow.Base(), slow.Countdown(monday.Add(10*time.Hour)))
	}
	quick := NewPredictor([]Sample{sample(c, monday.Add(-time.Hour), 14*time.Minute)}, monday)
	if quick.Base() != 14*time.Minute || quick.Countdown(monday.Add(10*time.Hour)) != 14*time.Minute {
		t.Fatalf("quick: base %v, countdown %v", quick.Base(), quick.Countdown(monday.Add(10*time.Hour)))
	}
}

func TestPredictorTurnaroundPerCarrier(t *testing.T) {
	mine, other := uuid.New(), uuid.New()
	d := func(m int) *time.Duration { v := time.Duration(m) * time.Minute; return &v }
	var samples []Sample
	for i, m := range []int{6, 8, 7, 9, 90} { // the 90 is a pause
		samples = append(samples, Sample{Carrier: mine, RequestedAt: monday.Add(-time.Duration(10-i) * time.Hour), Countdown: 15 * time.Minute, Turnaround: d(m)})
	}
	samples = append(samples, Sample{Carrier: other, RequestedAt: monday.Add(-time.Hour), Countdown: 15 * time.Minute, Turnaround: d(30)})
	p := NewPredictor(samples, monday)
	if got := p.Turnaround(mine); got != 7*time.Minute+30*time.Second {
		t.Fatalf("my turnaround = %v", got)
	}
	if got := p.Turnaround(other); got != 30*time.Minute {
		t.Fatalf("other turnaround = %v", got)
	}
	if got := p.Turnaround(uuid.New()); got != DefaultTurnaround {
		t.Fatalf("unknown carrier = %v", got)
	}
}

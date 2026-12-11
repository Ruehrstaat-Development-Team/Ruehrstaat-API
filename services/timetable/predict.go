package timetable

import (
	"cmp"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
)

// A jump cycle is the countdown (from plotting to departure: the game sets it, about 15
// minutes, longer while its servers are busy) and the turnaround (from arriving to plotting the
// next jump: the cooldown plus however long the owner takes). Both are predicted from the
// jumps the members' desktop apps reported.

const (
	// Without any samples.
	DefaultCountdown  = 15 * time.Minute
	DefaultTurnaround = 5 * time.Minute
	// Longer gaps between arriving and plotting are pauses, not turnarounds.
	MaxTurnaround = time.Hour
	// A countdown this much above the base means the game is busy.
	HighLoadMargin = 5 * time.Minute

	recentWindow      = 2 * time.Hour
	recentHalfLife    = 30 * time.Minute
	minRecentSamples  = 2
	horizonHalfLife   = 2 * time.Hour
	ProfileWindow     = 8 * 7 * 24 * time.Hour
	minBucketSamples  = 3
	turnaroundSamples = 20
)

// Sample is one observed jump, as the predictor needs it.
type Sample struct {
	Carrier     uuid.UUID
	RequestedAt time.Time
	Countdown   time.Duration
	Turnaround  *time.Duration
}

// Predictor predicts countdowns and turnarounds from the samples of the last weeks.
type Predictor struct {
	now     time.Time
	base    time.Duration
	recent  time.Duration
	recentN int
	weekly  [7 * 24]*time.Duration
	daily   [24]*time.Duration
	overall *time.Duration
	// Turnarounds per carrier, newest last.
	turnarounds map[uuid.UUID][]time.Duration
}

// NewPredictor builds a predictor for now from samples in any order. Samples older than the
// profile window or from the future are ignored.
func NewPredictor(samples []Sample, now time.Time) *Predictor {
	p := &Predictor{now: now, base: DefaultCountdown, turnarounds: map[uuid.UUID][]time.Duration{}}
	sorted := slices.Clone(samples)
	slices.SortFunc(sorted, func(a, b Sample) int { return a.RequestedAt.Compare(b.RequestedAt) })

	var weekly [7 * 24][]time.Duration
	var daily [24][]time.Duration
	var all []time.Duration
	var recent []weightedCountdown
	for _, s := range sorted {
		if s.RequestedAt.After(now) || now.Sub(s.RequestedAt) > ProfileWindow || s.Countdown <= 0 {
			continue
		}
		at := s.RequestedAt.UTC()
		weekly[hourOfWeek(at)] = append(weekly[hourOfWeek(at)], s.Countdown)
		daily[at.Hour()] = append(daily[at.Hour()], s.Countdown)
		all = append(all, s.Countdown)
		if age := now.Sub(s.RequestedAt); age <= recentWindow {
			recent = append(recent, weightedCountdown{s.Countdown, math.Pow(0.5, float64(age)/float64(recentHalfLife))})
			p.recentN++
		}
		if s.Turnaround != nil && *s.Turnaround > 0 && *s.Turnaround < MaxTurnaround {
			p.turnarounds[s.Carrier] = append(p.turnarounds[s.Carrier], *s.Turnaround)
		}
	}
	if len(all) > 0 {
		// The game's countdown when it isn't busy; jumps only ever show it shorter.
		p.base = min(DefaultCountdown, slices.Min(all))
		p.overall = median(all)
	}
	for i, values := range weekly {
		if len(values) >= minBucketSamples {
			p.weekly[i] = median(values)
		}
	}
	for i, values := range daily {
		if len(values) >= minBucketSamples {
			p.daily[i] = median(values)
		}
	}
	if p.recentN >= minRecentSamples {
		p.recent = weightedMedian(recent)
	}
	return p
}

type weightedCountdown struct {
	countdown time.Duration
	weight    float64
}

// weightedMedian is the countdown half the weight lies at or below: newer jumps count more,
// and one freak countdown (a jump left counting down for hours) doesn't drag it along.
func weightedMedian(values []weightedCountdown) time.Duration {
	slices.SortFunc(values, func(a, b weightedCountdown) int { return cmp.Compare(a.countdown, b.countdown) })
	var total float64
	for _, v := range values {
		total += v.weight
	}
	var sum float64
	for _, v := range values {
		sum += v.weight
		if sum >= total/2 {
			return v.countdown
		}
	}
	return values[len(values)-1].countdown
}

func hourOfWeek(t time.Time) int {
	return int(t.Weekday())*24 + t.Hour()
}

func median(values []time.Duration) *time.Duration {
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	m := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		m = (sorted[len(sorted)/2-1] + m) / 2
	}
	return &m
}

// Base is the game's countdown when it isn't busy: 15 minutes, or the shortest seen if shorter.
func (p *Predictor) Base() time.Duration { return p.base }

// Recent is the recency-weighted median countdown of the last two hours, and how many jumps it
// comes from; ok is false with too few of them.
func (p *Predictor) Recent() (countdown time.Duration, samples int, ok bool) {
	return p.recent, p.recentN, p.recentN >= minRecentSamples
}

// Profile is the usual countdown at time at: the median for that hour of the week, of the day,
// or of all samples, whichever has enough samples first.
func (p *Predictor) Profile(at time.Time) time.Duration {
	at = at.UTC()
	switch {
	case p.weekly[hourOfWeek(at)] != nil:
		return *p.weekly[hourOfWeek(at)]
	case p.daily[at.Hour()] != nil:
		return *p.daily[at.Hour()]
	case p.overall != nil:
		return *p.overall
	}
	return DefaultCountdown
}

// Countdown predicts the countdown of a jump plotted at time at: the current load for jumps
// soon, the usual load for that hour for jumps hours away.
func (p *Predictor) Countdown(at time.Time) time.Duration {
	profile := p.Profile(at)
	c := profile
	if recent, _, ok := p.Recent(); ok {
		ahead := max(at.Sub(p.now), 0)
		w := math.Pow(0.5, float64(ahead)/float64(horizonHalfLife))
		c = time.Duration(w*float64(recent) + (1-w)*float64(profile))
	}
	return max(c, p.base)
}

// HighLoad reports whether recent countdowns run well above the base.
func (p *Predictor) HighLoad() bool {
	recent, _, ok := p.Recent()
	return ok && recent >= p.base+HighLoadMargin
}

// Turnaround predicts how long after arriving the carrier's owner plots the next jump: the
// median of their last turnarounds.
func (p *Predictor) Turnaround(carrier uuid.UUID) time.Duration {
	values := p.turnarounds[carrier]
	if len(values) == 0 {
		return DefaultTurnaround
	}
	if len(values) > turnaroundSamples {
		values = values[len(values)-turnaroundSamples:]
	}
	return *median(values)
}

// Now is the time the predictor was built for.
func (p *Predictor) Now() time.Time { return p.now }

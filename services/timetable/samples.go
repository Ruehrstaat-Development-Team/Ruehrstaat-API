package timetable

import (
	"sync"
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// Countdowns longer than this are no countdowns (a broken clock).
	maxCountdown = 6 * time.Hour
	// Samples are kept this long.
	SampleRetention   = 90 * 24 * time.Hour
	predictorCacheFor = time.Minute
)

// RecordJump stores the sample of a jump the carrier's owner plotted at requestedAt, departing
// at departsAt, and returns its countdown. The same jump reported twice is stored once.
func RecordJump(tx *gorm.DB, carrierID uuid.UUID, requestedAt, departsAt time.Time) (time.Duration, bool, error) {
	requestedAt, departsAt = requestedAt.UTC(), departsAt.UTC()
	countdown := departsAt.Sub(requestedAt)
	if countdown <= 0 || countdown > maxCountdown {
		return 0, false, nil
	}
	sample := entities.CarrierJumpSample{
		ID:          uuid.New(),
		CarrierID:   carrierID,
		RequestedAt: requestedAt,
		DepartsAt:   departsAt,
		Countdown:   int(countdown / time.Second),
	}
	// The turnaround runs from the carrier's previous departure (its arrival) to this request.
	var previous []entities.CarrierJumpSample
	if err := tx.Where("carrier_id = ? AND cancelled = ? AND departs_at < ?", carrierID, false, requestedAt).
		Order("departs_at DESC").Limit(1).Find(&previous).Error; err != nil {
		return 0, false, err
	}
	if len(previous) == 1 {
		if gap := requestedAt.Sub(previous[0].DepartsAt); gap > 0 && gap < MaxTurnaround {
			s := int(gap / time.Second)
			sample.Turnaround = &s
		}
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "carrier_id"}, {Name: "requested_at"}},
		DoNothing: true,
	}).Create(&sample).Error; err != nil {
		return 0, false, err
	}
	forgetPredictor()
	return countdown, true, nil
}

// CancelJump marks the carrier's jump that was still to depart at cancelledAt as cancelled.
func CancelJump(tx *gorm.DB, carrierID uuid.UUID, cancelledAt time.Time) error {
	err := tx.Model(&entities.CarrierJumpSample{}).
		Where("carrier_id = ? AND cancelled = ? AND departs_at > ? AND requested_at <= ?", carrierID, false, cancelledAt.UTC(), cancelledAt.UTC()).
		Update("cancelled", true).Error
	forgetPredictor()
	return err
}

// PruneSamples deletes samples past the retention.
func PruneSamples(tx *gorm.DB, now time.Time) error {
	return tx.Where("requested_at < ?", now.Add(-SampleRetention)).Delete(&entities.CarrierJumpSample{}).Error
}

// The samples change seldom and every page load needs them, so they are kept for a minute.
var predictorCache struct {
	mu      sync.Mutex
	db      *gorm.DB
	at      time.Time
	samples []Sample
}

func forgetPredictor() {
	predictorCache.mu.Lock()
	predictorCache.db = nil
	predictorCache.mu.Unlock()
}

// LoadPredictor builds the predictor for now from the samples of the profile window.
func LoadPredictor(tx *gorm.DB, now time.Time) (*Predictor, error) {
	predictorCache.mu.Lock()
	cached := predictorCache.db == tx && now.Sub(predictorCache.at) < predictorCacheFor && !now.Before(predictorCache.at)
	samples := predictorCache.samples
	predictorCache.mu.Unlock()
	if cached {
		return NewPredictor(samples, now), nil
	}

	var rows []entities.CarrierJumpSample
	if err := tx.Where("cancelled = ? AND requested_at > ?", false, now.Add(-ProfileWindow)).Find(&rows).Error; err != nil {
		return nil, err
	}
	samples = make([]Sample, 0, len(rows))
	for _, r := range rows {
		s := Sample{Carrier: r.CarrierID, RequestedAt: r.RequestedAt, Countdown: time.Duration(r.Countdown) * time.Second}
		if r.Turnaround != nil {
			d := time.Duration(*r.Turnaround) * time.Second
			s.Turnaround = &d
		}
		samples = append(samples, s)
	}
	predictorCache.mu.Lock()
	predictorCache.db, predictorCache.at, predictorCache.samples = tx, now, samples
	predictorCache.mu.Unlock()
	return NewPredictor(samples, now), nil
}

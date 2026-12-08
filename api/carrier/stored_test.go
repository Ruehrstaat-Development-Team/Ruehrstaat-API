package carrier

import (
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"
)

func TestChangeStoredFollowsTradesSinceTheStats(t *testing.T) {
	stats := time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)
	cr := &entities.Carrier{CargoUsed: 5000}
	if changeStored(cr, stats, 100) {
		t.Fatal("followed a trade without carrier management figures")
	}
	cr.CargoSince = &stats
	if changeStored(cr, stats.Add(-time.Minute), 100) || changeStored(cr, stats, 100) {
		t.Fatal("followed a trade the figures already hold")
	}
	if !changeStored(cr, stats.Add(time.Minute), 700) || cr.CargoChange != 700 {
		t.Fatalf("after storing 700 t: %d", cr.CargoChange)
	}
	if !changeStored(cr, stats.Add(2*time.Minute), -9000) || cr.CargoChange != -5000 {
		t.Fatalf("an empty hold is the floor: %d", cr.CargoChange)
	}
	if changeStored(cr, stats.Add(3*time.Minute), -1) {
		t.Fatal("moved below an empty hold")
	}
}

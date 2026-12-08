package logistics

import (
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDepartedJumpsNotifyTheirOperations(t *testing.T) {
	database, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	// The carrier entity's defaults are Postgres; these are the columns the watcher reads.
	if err := database.Exec("CREATE TABLE carriers (id TEXT PRIMARY KEY, name TEXT NOT NULL, location_since DATETIME, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)").Error; err != nil {
		t.Fatal(err)
	}
	if err := database.AutoMigrate(&entities.OperationCarrier{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	departing, later := uuid.New(), uuid.New()
	departs, departsLater := now.Add(-2*time.Second), now.Add(10*time.Minute)
	for id, at := range map[uuid.UUID]time.Time{departing: departs, later: departsLater} {
		if err := database.Exec("INSERT INTO carriers (id, name, location_since) VALUES (?, 'Carrier', ?)", id, at).Error; err != nil {
			t.Fatal(err)
		}
	}
	opDeparting, opLater := uuid.New(), uuid.New()
	for _, link := range []entities.OperationCarrier{{OperationID: opDeparting, CarrierID: departing, AddedAt: now}, {OperationID: opLater, CarrierID: later, AddedAt: now}} {
		if err := database.Create(&link).Error; err != nil {
			t.Fatal(err)
		}
	}
	gotDeparting, stopDeparting := Subscribe(opDeparting)
	defer stopDeparting()
	gotLater, stopLater := Subscribe(opLater)
	defer stopLater()

	next := notifyDepartures(database, now.Add(-departureTick), now)
	if !next.Equal(now) {
		t.Fatalf("next look starts at %v, want %v", next, now)
	}
	select {
	case <-gotDeparting:
	default:
		t.Fatal("no notice for the carrier that departed")
	}
	select {
	case <-gotLater:
		t.Fatal("notice for a jump that hasn't departed")
	default:
	}

	// The next window doesn't notify the same departure again.
	notifyDepartures(database, now, now.Add(departureTick))
	select {
	case <-gotDeparting:
		t.Fatal("second notice for the same departure")
	default:
	}
}

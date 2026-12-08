package migrations

import (
	"testing"
	"time"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// The project tables as gorm created them before the rename (db/entities/colonisation.go).
type colonisationProject struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	Name         string    `gorm:"type:varchar(120);not null"`
	System       string    `gorm:"type:varchar(128);not null;default:''"`
	SiteMarketID *int64    `gorm:"index"`
	Status       string    `gorm:"type:varchar(16);not null;default:'active';index"`
	CreatedByID  uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type colonisationProjectResource struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Commodity string    `gorm:"type:varchar(64);primaryKey"`
	Required  int64     `gorm:"not null;default:0"`
	Provided  int64     `gorm:"not null;default:0"`
}

type colonisationParticipant struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	JoinedAt  time.Time `gorm:"not null"`
}

type colonisationProjectCarrier struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey"`
	CarrierID uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	AddedByID uuid.UUID `gorm:"type:uuid;not null"`
	AddedAt   time.Time `gorm:"not null"`
}

// A database from before the rename: colonisation tables with rows, and the empty logistics
// tables the startup AutoMigrate created next to them.
func TestLogisticsMigrationKeepsTheProjects(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	active, complete, user, carrier := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	created := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	if err := db.AutoMigrate(&colonisationProject{}, &colonisationProjectResource{}, &colonisationParticipant{}, &colonisationProjectCarrier{}); err != nil {
		t.Fatal(err)
	}
	for _, insert := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO colonisation_projects (id, name, system, site_market_id, status, created_by_id, created_at, updated_at) VALUES (?, 'Linnaeus Legacy', 'HIP 34138', 3960461314, 'active', ?, ?, ?)", []any{active, user, created, created}},
		{"INSERT INTO colonisation_projects (id, name, system, site_market_id, status, created_by_id, created_at, updated_at) VALUES (?, 'Old site', 'Sol', NULL, 'complete', ?, ?, ?)", []any{complete, user, created, created.Add(time.Hour)}},
		{"INSERT INTO colonisation_project_resources (project_id, commodity, required, provided) VALUES (?, 'steel', 2437, 10)", []any{complete}},
		{"INSERT INTO colonisation_participants (project_id, user_id, joined_at) VALUES (?, ?, ?)", []any{active, user, created}},
		{"INSERT INTO colonisation_project_carriers (project_id, carrier_id, added_by_id, added_at) VALUES (?, ?, ?, ?)", []any{active, carrier, user, created}},
	} {
		if err := db.Exec(insert.sql, insert.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(logisticsTables...); err != nil {
		t.Fatal(err)
	}

	if err := migrationLogistics.Up(db); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"colonisation_projects", "colonisation_project_resources", "colonisation_participants", "colonisation_project_carriers"} {
		if db.Migrator().HasTable(old) {
			t.Fatalf("%s is still there", old)
		}
	}

	var operations []entities.LogisticsOperation
	if err := db.Order("name").Find(&operations).Error; err != nil {
		t.Fatal(err)
	}
	if len(operations) != 2 {
		t.Fatalf("operations = %v", operations)
	}
	linnaeus, old := operations[0], operations[1]
	if linnaeus.Type != entities.OperationColonisation || linnaeus.Phase != entities.PhaseLoading || linnaeus.Status != entities.OperationActive ||
		linnaeus.SiteMarketID == nil || *linnaeus.SiteMarketID != 3960461314 || len(linnaeus.History) != 1 || !linnaeus.History[0].At.Equal(created) {
		t.Fatalf("Linnaeus Legacy = %+v", linnaeus)
	}
	if old.Phase != entities.PhaseDone || old.Status != entities.OperationActive || len(old.History) != 2 || old.History[1].Phase != entities.PhaseDone {
		t.Fatalf("finished project = %+v", old)
	}

	var targets []entities.OperationTarget
	var participants []entities.OperationParticipant
	var carriers []entities.OperationCarrier
	db.Find(&targets)
	db.Find(&participants)
	db.Find(&carriers)
	if len(targets) != 1 || targets[0].OperationID != complete || targets[0].Required != 2437 || targets[0].Fill {
		t.Fatalf("targets = %+v", targets)
	}
	if len(participants) != 1 || participants[0].OperationID != active || len(carriers) != 1 || carriers[0].CarrierID != carrier || carriers[0].Space != nil {
		t.Fatalf("participants = %+v, carriers = %+v", participants, carriers)
	}

	// Running it again (a fresh start) changes nothing.
	if err := migrationLogistics.Up(db); err != nil {
		t.Fatal(err)
	}
}

func TestLogisticsMigrationStopsWhenBothTablesHoldRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(logisticsTables...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&colonisationParticipant{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	db.Exec("INSERT INTO colonisation_participants (project_id, user_id, joined_at) VALUES (?, ?, ?)", uuid.New(), uuid.New(), now)
	db.Create(&entities.OperationParticipant{OperationID: uuid.New(), UserID: uuid.New(), JoinedAt: now})
	err = migrationLogistics.Up(db)
	if err == nil || isAlreadyExistsError(err) {
		t.Fatalf("err = %v", err)
	}
}

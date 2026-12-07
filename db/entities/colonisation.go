package entities

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ConstructionSite is a colonisation construction site as the latest ColonisationConstructionDepot
// event of any commander showed it.
type ConstructionSite struct {
	MarketID    int64                 `gorm:"primaryKey;autoIncrement:false"`
	Name        string                `gorm:"type:varchar(128);not null;default:''"`
	System      string                `gorm:"type:varchar(128);not null;default:''"`
	StationType string                `gorm:"type:varchar(64);not null;default:''"`
	Progress    float64               `gorm:"not null;default:0"` // 0 to 1
	Complete    bool                  `gorm:"not null;default:false"`
	Failed      bool                  `gorm:"not null;default:false"`
	Resources   ConstructionResources `gorm:"type:jsonb"`
	// Journal time of the event; older events don't change the site.
	SeenAt    time.Time `gorm:"not null;index"`
	UpdatedAt time.Time
}

// ConstructionResource is one commodity a site needs and how much of it has been handed in.
type ConstructionResource struct {
	Commodity string `json:"commodity"` // journal symbol, "steel"
	Required  int64  `json:"required"`
	Provided  int64  `json:"provided"`
	Payment   int64  `json:"payment"` // credits per tonne
}

type ConstructionResources []ConstructionResource

func (r ConstructionResources) Value() (driver.Value, error) { return jsonValue(r) }
func (r *ConstructionResources) Scan(value any) error {
	return scanJSON(value, (*[]ConstructionResource)(r))
}

type ColonisationProjectStatus string

const (
	ColonisationProjectActive   ColonisationProjectStatus = "active"
	ColonisationProjectComplete ColonisationProjectStatus = "complete"
	ColonisationProjectArchived ColonisationProjectStatus = "archived"
)

func IsValidColonisationProjectStatus(s ColonisationProjectStatus) bool {
	return s == ColonisationProjectActive || s == ColonisationProjectComplete || s == ColonisationProjectArchived
}

// ColonisationProject is the squadron's effort to build one construction site. With a linked
// site the requirements come from the game; without one they are entered by hand.
type ColonisationProject struct {
	ID           uuid.UUID                 `gorm:"type:uuid;primaryKey"`
	Name         string                    `gorm:"type:varchar(120);not null"`
	System       string                    `gorm:"type:varchar(128);not null;default:''"`
	SiteMarketID *int64                    `gorm:"index"`
	Status       ColonisationProjectStatus `gorm:"type:varchar(16);not null;default:'active';index"`
	CreatedByID  uuid.UUID                 `gorm:"type:uuid;not null"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ColonisationProjectResource is a requirement entered by hand, for projects without a site.
type ColonisationProjectResource struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Commodity string    `gorm:"type:varchar(64);primaryKey"`
	Required  int64     `gorm:"not null;default:0"`
	Provided  int64     `gorm:"not null;default:0"`
}

// ColonisationParticipant is a commander hauling for a project: their ship cargo counts.
type ColonisationParticipant struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	JoinedAt  time.Time `gorm:"not null"`
}

// ColonisationProjectCarrier is a carrier whose counted cargo counts for a project.
type ColonisationProjectCarrier struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey"`
	CarrierID uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	AddedByID uuid.UUID `gorm:"type:uuid;not null"`
	AddedAt   time.Time `gorm:"not null"`
}

// CarrierCargo is one commodity in a carrier's hold: the owner's count, moved by the
// purchases, sales and transfers commanders' journals report at the carrier since.
type CarrierCargo struct {
	CarrierID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Commodity string    `gorm:"type:varchar(64);primaryKey"`
	Count     int64     `gorm:"not null;default:0"`
	// When the owner last counted this commodity; changes from before then are in the count.
	CountedAt *time.Time
	// Journal time of the latest change (or the count). A market seen before then can't
	// raise the count to its listed stock.
	ChangedAt time.Time `gorm:"not null"`
	UpdatedAt time.Time
}

func (CarrierCargo) TableName() string { return "carrier_cargo" }

// CommanderCargo is a commander's ship cargo as their latest Cargo.json showed it.
type CommanderCargo struct {
	UserID    uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Items     CargoItems `gorm:"type:jsonb"`
	SeenAt    time.Time  `gorm:"not null"` // journal time
	UpdatedAt time.Time
}

func (CommanderCargo) TableName() string { return "commander_cargo" }

type CargoItem struct {
	Commodity string `json:"commodity"` // journal symbol, "steel"
	Count     int64  `json:"count"`
}

type CargoItems []CargoItem

func (c CargoItems) Value() (driver.Value, error) { return jsonValue(c) }
func (c *CargoItems) Scan(value any) error        { return scanJSON(value, (*[]CargoItem)(c)) }

func jsonValue[T any](v []T) (driver.Value, error) {
	if v == nil {
		return nil, nil
	}
	data, err := json.Marshal(v)
	return string(data), err
}

func scanJSON[T any](value any, into *[]T) error {
	switch data := value.(type) {
	case nil:
		*into = nil
		return nil
	case []byte:
		return json.Unmarshal(data, into)
	case string:
		return json.Unmarshal([]byte(data), into)
	default:
		return fmt.Errorf("json column: unexpected %T", value)
	}
}

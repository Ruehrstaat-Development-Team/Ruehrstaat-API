package entities

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"slices"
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

// OperationType is what a logistics operation hauls for. It decides where "delivered" comes
// from and which phases the operation goes through.
type OperationType string

const (
	// Build a colonisation construction site; delivered is what the site has received.
	OperationColonisation OperationType = "colonisation"
	// A station pays top prices for a while (Rackham's Peak's public holiday).
	OperationEvent OperationType = "event"
	// Deliver to a community goal's station before it expires.
	OperationCommunityGoal OperationType = "community-goal"
	// Buy cheap at one market, carry, sell dear at another.
	OperationTrade OperationType = "trade"
	// Miners sell to the carrier, which then sells elsewhere.
	OperationMining OperationType = "mining"
	// Fill a carrier (tritium for a long trip, stock for an expedition); nothing is delivered.
	OperationSupply OperationType = "supply"
)

var operationTypes = []OperationType{OperationColonisation, OperationEvent, OperationCommunityGoal, OperationTrade, OperationMining, OperationSupply}

func IsValidOperationType(t OperationType) bool {
	return slices.Contains(operationTypes, t)
}

// OperationPhase is where an operation stands. Every type goes through them in this order;
// supply operations have no underway or selling phase.
type OperationPhase string

const (
	PhasePlanning OperationPhase = "planning"
	PhaseLoading  OperationPhase = "loading"
	PhaseUnderway OperationPhase = "underway"
	// Selling at the destination, or delivering to a construction site or community goal.
	PhaseSelling OperationPhase = "selling"
	PhaseDone    OperationPhase = "done"
)

var allPhases = []OperationPhase{PhasePlanning, PhaseLoading, PhaseUnderway, PhaseSelling, PhaseDone}

// Phases lists the phases an operation of this type goes through, in order.
func (t OperationType) Phases() []OperationPhase {
	if t == OperationSupply {
		return []OperationPhase{PhasePlanning, PhaseLoading, PhaseDone}
	}
	return allPhases
}

// FirstPhase is where a new operation of this type starts: colonisation and supply load right
// away, the others are planned first (a holiday or a goal may not happen).
func (t OperationType) FirstPhase() OperationPhase {
	if t == OperationColonisation || t == OperationSupply {
		return PhaseLoading
	}
	return PhasePlanning
}

// SellingTypes are the operations whose participants' sales at the destination count as
// delivered: not colonisation (the site counts what is handed in) and not supply (nothing is).
var SellingTypes = []OperationType{OperationEvent, OperationCommunityGoal, OperationTrade, OperationMining}

// SellingPhases are when sales at the destination count: from loading (a goal may take
// deliveries straight away) until the operation is done.
var SellingPhases = []OperationPhase{PhaseLoading, PhaseUnderway, PhaseSelling}

func (t OperationType) Sells() bool {
	return slices.Contains(SellingTypes, t)
}

// Loads reports whether the phase still takes cargo on: targets of "as much as possible" only
// count the carriers' room until then.
func (p OperationPhase) Loads() bool {
	return p == PhasePlanning || p == PhaseLoading
}

type OperationStatus string

const (
	OperationActive   OperationStatus = "active"
	OperationArchived OperationStatus = "archived"
)

func IsValidOperationStatus(s OperationStatus) bool {
	return s == OperationActive || s == OperationArchived
}

// LogisticsOperation is the squadron hauling for one goal: building a construction site,
// selling at an event, a community goal, a trade run, mining or stocking a carrier. With a
// linked construction site the targets come from the game; otherwise they are entered by hand.
type LogisticsOperation struct {
	ID   uuid.UUID     `gorm:"type:uuid;primaryKey"`
	Type OperationType `gorm:"type:varchar(24);not null;default:'colonisation';index"`
	Name string        `gorm:"type:varchar(120);not null"`
	// The destination: a system, and the station there the cargo is sold or handed in at.
	System  string `gorm:"type:varchar(128);not null;default:''"`
	Station string `gorm:"type:varchar(128);not null;default:''"`
	// Where the cargo is loaded, if anywhere in particular.
	SourceSystem  string `gorm:"type:varchar(128);not null;default:''"`
	SourceStation string `gorm:"type:varchar(128);not null;default:''"`
	SiteMarketID  *int64 `gorm:"index"`
	// The destination station's market, from the first participant's sale there that matched
	// it by name; later sales match by this.
	DestinationMarketID *int64 `gorm:"index"`
	// A community goal operation's goal, once someone's app has reported it.
	GoalID *int64 `gorm:"index"`
	// When the event runs (a holiday, a goal's deadline); both optional.
	WindowStart *time.Time
	WindowEnd   *time.Time
	Notes       string          `gorm:"type:text;not null;default:''"`
	Phase       OperationPhase  `gorm:"type:varchar(16);not null;default:'loading';index"`
	History     PhaseChanges    `gorm:"type:jsonb"`
	Status      OperationStatus `gorm:"type:varchar(16);not null;default:'active';index"`
	CreatedByID uuid.UUID       `gorm:"type:uuid;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// LogisticsSale is a participant's sale of one of an operation's commodities at its
// destination, as their desktop app reported it. Sales anywhere else aren't stored.
type LogisticsSale struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	OperationID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_logistics_sale_once,priority:1"`
	UserID      uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_logistics_sale_once,priority:2"`
	MarketID    int64     `gorm:"not null;uniqueIndex:idx_logistics_sale_once,priority:3"`
	Commodity   string    `gorm:"type:varchar(64);not null;uniqueIndex:idx_logistics_sale_once,priority:4"`
	// Journal time of the sale; with the rest of the key it keeps a resent sale from counting twice.
	SoldAt    time.Time `gorm:"not null;uniqueIndex:idx_logistics_sale_once,priority:5"`
	Count     int64     `gorm:"not null"`
	Price     int64     `gorm:"not null"` // credits per tonne
	CreatedAt time.Time
}

func (LogisticsSale) TableName() string { return "logistics_sales" }

// CommunityGoal is a community goal as the newest report of a commander's app had it. The
// journal names its station only by name and doesn't say which commodities it takes.
type CommunityGoal struct {
	ID           int64  `gorm:"primaryKey;autoIncrement:false"` // the game's CGID
	Title        string `gorm:"type:varchar(200);not null"`
	System       string `gorm:"type:varchar(128);not null;default:''"`
	Station      string `gorm:"type:varchar(128);not null;default:''"`
	Expiry       *time.Time
	Complete     bool   `gorm:"not null;default:false"`
	Total        int64  `gorm:"not null;default:0"` // all commanders' contributions
	Contributors int64  `gorm:"not null;default:0"`
	TopTier      string `gorm:"type:varchar(32);not null;default:''"`
	TierReached  string `gorm:"type:varchar(32);not null;default:''"`
	// Journal time of the report these figures come from.
	SeenAt time.Time `gorm:"not null;index"`
}

func (CommunityGoal) TableName() string { return "community_goals" }

// CommunityGoalPlayer is a commander's part in a community goal, from their own app.
type CommunityGoalPlayer struct {
	GoalID       int64     `gorm:"primaryKey;autoIncrement:false"`
	UserID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	Contribution int64     `gorm:"not null;default:0"`
	// The band they are in (75: the top 75 %), or in the top ranks of TopRankSize commanders.
	Percentile  int64     `gorm:"not null;default:0"`
	TopRankSize int64     `gorm:"not null;default:0"`
	InTopRank   bool      `gorm:"not null;default:false"`
	Bonus       int64     `gorm:"not null;default:0"` // their reward at the tier reached
	SeenAt      time.Time `gorm:"not null"`
}

func (CommunityGoalPlayer) TableName() string { return "community_goal_players" }

// PhaseChange is one step of an operation, for its phase track.
type PhaseChange struct {
	Phase OperationPhase `json:"phase"`
	At    time.Time      `json:"at"`
	// Who moved it; nil when the game did (a finished construction site).
	ByID *uuid.UUID `json:"byId,omitempty"`
}

type PhaseChanges []PhaseChange

func (p PhaseChanges) Value() (driver.Value, error) { return jsonValue(p) }
func (p *PhaseChanges) Scan(value any) error        { return scanJSON(value, (*[]PhaseChange)(p)) }

// OperationTarget is a commodity an operation hauls, entered by hand (for colonisation
// operations without a site). Fill means "as much as possible": the carriers' room decides.
type OperationTarget struct {
	OperationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	Commodity   string    `gorm:"type:varchar(64);primaryKey"`
	Required    int64     `gorm:"not null;default:0"`
	Provided    int64     `gorm:"not null;default:0"`
	Fill        bool      `gorm:"not null;default:false"`
	// For fill targets once loading is over: how much was loaded, so carriers emptying while
	// selling don't count as room to load again.
	Loaded *int64
}

func (OperationTarget) TableName() string { return "logistics_operation_targets" }

// OperationParticipant is a commander hauling for an operation: their ship cargo counts.
type OperationParticipant struct {
	OperationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID      uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	JoinedAt    time.Time `gorm:"not null"`
}

func (OperationParticipant) TableName() string { return "logistics_participants" }

// OperationCarrier is a carrier whose counted cargo counts for an operation.
type OperationCarrier struct {
	OperationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	CarrierID   uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	AddedByID   uuid.UUID `gorm:"type:uuid;not null"`
	AddedAt     time.Time `gorm:"not null"`
	// Tonnes of the hold the owner gives the operation; nil while unknown. Taken from the
	// carrier's free space when it joins, if the owner's app reported it.
	Space *int64
	// The carrier's timetable for the operation, if one is linked: the operation shows the
	// route while it is underway.
	RouteID *uuid.UUID `gorm:"type:uuid;index"`
}

func (OperationCarrier) TableName() string { return "logistics_operation_carriers" }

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

// CommanderCargo is a commander's ship cargo as their latest Cargo.json showed it. One account
// may fly several commanders (User.AltCmdrNames), each with a ship of its own: Commander is the
// journal's commander in lower case, empty for uploads that didn't name one.
type CommanderCargo struct {
	UserID    uuid.UUID  `gorm:"type:uuid;primaryKey"`
	Commander string     `gorm:"type:varchar(255);primaryKey;not null;default:''"`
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

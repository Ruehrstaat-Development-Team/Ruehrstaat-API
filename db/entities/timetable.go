package entities

import (
	"time"

	"github.com/google/uuid"
)

// RouteStatus is where a carrier's timetable stands. A carrier has at most one active route.
type RouteStatus string

const (
	// The carrier follows it (or will).
	RouteActive RouteStatus = "active"
	// The carrier reached the last stop.
	RouteDone RouteStatus = "done"
	// A newer route for the carrier was imported.
	RouteReplaced RouteStatus = "replaced"
	// The owner put it away.
	RouteArchived RouteStatus = "archived"
)

func IsValidRouteStatus(s RouteStatus) bool {
	switch s {
	case RouteActive, RouteDone, RouteReplaced, RouteArchived:
		return true
	}
	return false
}

// CarrierRoute is a carrier's timetable: a route spansh plotted, the owner's plan for it (when
// it departs, where it stays longer) and how far the carrier got, as the journal showed it.
type CarrierRoute struct {
	ID        uuid.UUID   `gorm:"type:uuid;primaryKey"`
	CarrierID uuid.UUID   `gorm:"type:uuid;not null;index"`
	Name      string      `gorm:"type:varchar(120);not null"`
	SpanshJob string      `gorm:"type:varchar(64);not null;default:''"`
	Status    RouteStatus `gorm:"type:varchar(16);not null;default:'active';index"`
	// When the carrier is to jump away from the first stop; nil while the owner hasn't said.
	DepartAt *time.Time
	// Light years, jumps and tons of tritium of the whole route, as spansh plotted it.
	Distance    float64 `gorm:"not null;default:0"`
	Jumps       int     `gorm:"not null;default:0"`
	TritiumUsed int     `gorm:"not null;default:0"`
	// When it became done, replaced or archived.
	EndedAt     *time.Time
	CreatedByID uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CarrierRouteStop is one system of a route. Position 0 is where the route starts.
type CarrierRouteStop struct {
	RouteID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	Position int       `gorm:"primaryKey;autoIncrement:false"`
	Name     string    `gorm:"type:varchar(128);not null"`
	// The game's id64 of the system; 0 if spansh had none.
	SystemAddress int64   `gorm:"not null;default:0;index"`
	X             float64 `gorm:"not null;default:0"`
	Y             float64 `gorm:"not null;default:0"`
	Z             float64 `gorm:"not null;default:0"`
	// Light years from the stop before and to the end of the route.
	Distance              float64 `gorm:"not null;default:0"`
	DistanceToDestination float64 `gorm:"not null;default:0"`
	// Tritium the jump here burns and what is left in the depot after it. Spansh counts the
	// depot only, so MustRestock mostly means: move tritium from the hold into the depot.
	FuelUsed        int  `gorm:"not null;default:0"`
	FuelInTank      int  `gorm:"not null;default:0"`
	MustRestock     bool `gorm:"not null;default:false"`
	RestockAmount   int  `gorm:"not null;default:0"`
	Waypoint        bool `gorm:"not null;default:false"` // a destination the route was plotted through
	IcyRing         bool `gorm:"not null;default:false"`
	Pristine        bool `gorm:"not null;default:false"`
	TritiumInMarket int  `gorm:"not null;default:0"`

	// The owner's plan: a layover is a stop the carrier stays at longer than one jump; it may
	// get the time the carrier jumps on, and a note.
	Layover  bool       `gorm:"not null;default:false"`
	DepartAt *time.Time `gorm:"column:depart_at"`
	Note     string     `gorm:"type:varchar(140);not null;default:''"`
	// Planned seconds from arrival to departure at an ordinary stop, as predicted when the plan
	// was last set: the fixed timetable delays are measured against.
	PlannedStay int `gorm:"not null;default:0"`

	// What the journal showed: when the carrier got here (the jump's departure time, which may
	// still be ahead while the jump is pending), or that it jumped past this stop, or was seen
	// here without a jump on record.
	ArrivedAt *time.Time
	Skipped   bool `gorm:"not null;default:false"`
	Sighted   bool `gorm:"not null;default:false"`
}

// Kinds of route notices.
const (
	NoticeAuto  = "auto"
	NoticeOwner = "owner"
)

// CarrierRouteNotice says why a carrier is late or what is going on, as DB's notices do. The
// API sets and clears automatic ones; the owner adds and clears their own.
type CarrierRouteNotice struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	RouteID  uuid.UUID `gorm:"type:uuid;not null;index"`
	Position int       `gorm:"not null;default:0"` // the stop it starts at
	Kind     string    `gorm:"type:varchar(8);not null"`
	Code     string    `gorm:"type:varchar(32);not null"`
	// Free text of an owner notice of code "other"; for automatic notices, a detail such as the
	// system an off-route jump goes to.
	Text        string `gorm:"type:varchar(140);not null;default:''"`
	Active      bool   `gorm:"not null;default:true;index"`
	CreatedByID *uuid.UUID
	CreatedAt   time.Time
	ClearedAt   *time.Time
}

// CarrierJumpSample is one scheduled jump of any carrier: how long the game counted down
// (it lengthens the countdown when its servers are busy) and how long the owner took to plot it
// after the jump before. Timetables predict jump times from these.
type CarrierJumpSample struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	CarrierID   uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_jump_sample_request"`
	RequestedAt time.Time `gorm:"not null;uniqueIndex:idx_jump_sample_request;index"`
	DepartsAt   time.Time `gorm:"not null"`
	// Seconds from request to departure.
	Countdown int `gorm:"not null"`
	// Seconds from the carrier's previous departure (its arrival) to this request; nil when
	// unknown or longer than a turnaround (a pause).
	Turnaround *int
	Cancelled  bool `gorm:"not null;default:false"`
	CreatedAt  time.Time
}

package entities

import "time"

// CommodityKind says what a commodity is in the game. Trade commodities are what markets and
// carriers deal in; the others are listed only when someone has them.
type CommodityKind string

const (
	CommodityKindTrade   CommodityKind = "trade"
	CommodityKindRare    CommodityKind = "rare"
	CommodityKindSalvage CommodityKind = "salvage"
	CommodityKindLimpet  CommodityKind = "limpet"
)

// Commodity is one entry of the game's commodity list, keyed by Frontier's id. The list comes
// from EDCD's FDevIDs; commodities first seen in a journal upload are added as Learned until
// the next list update knows them.
type Commodity struct {
	ID int64 `gorm:"primaryKey;autoIncrement:false"`
	// Journal symbol in lower case ("steel"), as in Market.json, Cargo.json and trade events.
	Symbol    string        `gorm:"type:varchar(64);not null;uniqueIndex"`
	Name      string        `gorm:"type:varchar(128);not null"`
	Category  string        `gorm:"type:varchar(64);not null"`
	Kind      CommodityKind `gorm:"type:varchar(16);not null"`
	Learned   bool          `gorm:"type:boolean;not null;default:false"`
	UpdatedAt time.Time
}

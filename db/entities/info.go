package entities

import (
	"time"

	"github.com/google/uuid"
)

// InfoCategory groups information documents. The frontend translates the keys.
type InfoCategory string

const (
	InfoCategoryGettingStarted  InfoCategory = "getting-started"
	InfoCategorySquadron        InfoCategory = "squadron"
	InfoCategoryFleetCarriers   InfoCategory = "fleet-carriers"
	InfoCategoryShipsOutfitting InfoCategory = "ships-outfitting"
	InfoCategoryEngineering     InfoCategory = "engineering"
	InfoCategoryTrading         InfoCategory = "trading"
	InfoCategoryMining          InfoCategory = "mining"
	InfoCategoryExploration     InfoCategory = "exploration"
	InfoCategoryCombat          InfoCategory = "combat"
	InfoCategoryPowerplayBGS    InfoCategory = "powerplay-bgs"
	InfoCategoryOnFoot          InfoCategory = "on-foot"
	InfoCategoryTools           InfoCategory = "tools"
	InfoCategoryOther           InfoCategory = "other"
)

var InfoCategories = []InfoCategory{
	InfoCategoryGettingStarted,
	InfoCategorySquadron,
	InfoCategoryFleetCarriers,
	InfoCategoryShipsOutfitting,
	InfoCategoryEngineering,
	InfoCategoryTrading,
	InfoCategoryMining,
	InfoCategoryExploration,
	InfoCategoryCombat,
	InfoCategoryPowerplayBGS,
	InfoCategoryOnFoot,
	InfoCategoryTools,
	InfoCategoryOther,
}

func IsValidInfoCategory(category InfoCategory) bool {
	for _, c := range InfoCategories {
		if c == category {
			return true
		}
	}
	return false
}

// InfoVisibility says who may read a document.
type InfoVisibility string

const (
	InfoVisibilityPublic  InfoVisibility = "public"
	InfoVisibilityMembers InfoVisibility = "members"
	InfoVisibilityStaff   InfoVisibility = "staff"
)

func IsValidInfoVisibility(visibility InfoVisibility) bool {
	return visibility == InfoVisibilityPublic || visibility == InfoVisibilityMembers || visibility == InfoVisibilityStaff
}

// ReadableInfoVisibilities lists the visibilities a viewer may read; nil is a visitor.
func ReadableInfoVisibilities(viewer *User) []InfoVisibility {
	visible := []InfoVisibility{InfoVisibilityPublic}
	if viewer != nil && viewer.CanSeeMembersContent() {
		visible = append(visible, InfoVisibilityMembers)
	}
	if viewer != nil && viewer.IsStaff() {
		visible = append(visible, InfoVisibilityStaff)
	}
	return visible
}

// CanReadInfoVisibility reports whether a viewer (nil: visitor) may read a document of this visibility.
func CanReadInfoVisibility(viewer *User, visibility InfoVisibility) bool {
	for _, v := range ReadableInfoVisibilities(viewer) {
		if v == visibility {
			return true
		}
	}
	return false
}

type InfoDocument struct {
	ID          uuid.UUID      `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Title       string         `gorm:"type:varchar(120);not null"`
	Summary     string         `gorm:"type:varchar(300);not null;default:''"`
	Category    InfoCategory   `gorm:"type:varchar(32);not null;index"`
	Visibility  InfoVisibility `gorm:"type:varchar(16);not null;index"`
	CreatedByID uuid.UUID      `gorm:"type:uuid;not null"`
	UpdatedByID uuid.UUID      `gorm:"type:uuid;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type InfoBlockType string

const (
	InfoBlockChapter InfoBlockType = "chapter"
	InfoBlockText    InfoBlockType = "text"
	InfoBlockImage   InfoBlockType = "image"
)

func IsValidInfoBlockType(t InfoBlockType) bool {
	return t == InfoBlockChapter || t == InfoBlockText || t == InfoBlockImage
}

// InfoBlock is one node of a document's tree: a chapter (which holds other blocks), a text or an image.
type InfoBlock struct {
	ID         uuid.UUID     `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	DocumentID uuid.UUID     `gorm:"type:uuid;not null;index"`
	Document   *InfoDocument `gorm:"foreignKey:DocumentID;constraint:OnDelete:CASCADE"`
	ParentID   *uuid.UUID    `gorm:"type:uuid;index"`
	Type       InfoBlockType `gorm:"type:varchar(16);not null"`
	// Order among the siblings, 0..n-1.
	Position int    `gorm:"type:integer;not null"`
	Heading  string `gorm:"type:varchar(120);not null;default:''"`
	// TipTap (ProseMirror) JSON of a text block.
	Content   *string    `gorm:"type:jsonb"`
	PlainText string     `gorm:"type:text;not null;default:''"`
	MediaID   *uuid.UUID `gorm:"type:uuid;index"`
	Caption   string     `gorm:"type:varchar(300);not null;default:''"`
	// Raised on every change; an edit based on an older version is refused (optimistic locking).
	Version   int `gorm:"type:integer;not null;default:1"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// InfoLink records that a text block links to a document, for backlinks.
type InfoLink struct {
	FromBlockID    uuid.UUID     `gorm:"type:uuid;primaryKey"`
	FromBlock      *InfoBlock    `gorm:"foreignKey:FromBlockID;constraint:OnDelete:CASCADE"`
	ToDocumentID   uuid.UUID     `gorm:"type:uuid;primaryKey;index"`
	ToDocument     *InfoDocument `gorm:"foreignKey:ToDocumentID;constraint:OnDelete:CASCADE"`
	FromDocumentID uuid.UUID     `gorm:"type:uuid;not null;index"`
	FromDocument   *InfoDocument `gorm:"foreignKey:FromDocumentID;constraint:OnDelete:CASCADE"`
}

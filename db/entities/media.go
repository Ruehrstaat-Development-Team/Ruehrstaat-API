package entities

import (
	"time"

	"github.com/google/uuid"
)

// MediaPurpose says which feature owns an uploaded image, and so who may see it.
type MediaPurpose string

const (
	MediaPurposeInfo    MediaPurpose = "info"
	MediaPurposeGallery MediaPurpose = "gallery"
)

// MediaAsset is an uploaded image. Its files (original, display and thumbnail sizes) live in the upload directory.
type MediaAsset struct {
	ID           uuid.UUID    `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Purpose      MediaPurpose `gorm:"type:varchar(32);not null;index"`
	ContentType  string       `gorm:"type:varchar(64);not null"`
	OriginalName string       `gorm:"type:varchar(255);not null;default:''"`
	SizeBytes    int64        `gorm:"type:bigint;not null"`
	Width        int          `gorm:"type:integer;not null"`
	Height       int          `gorm:"type:integer;not null"`
	CreatedByID  uuid.UUID    `gorm:"type:uuid;not null;index"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

package entities

import (
	"time"

	"github.com/google/uuid"
)

// GalleryAlbum groups gallery images. Albums are managed by staff; members pick one when uploading.
type GalleryAlbum struct {
	ID          uuid.UUID `gorm:"type:uuid;default:uuid_generate_v4();primaryKey"`
	Title       string    `gorm:"type:varchar(120);not null"`
	Description string    `gorm:"type:varchar(1000);not null;default:''"`
	// A GalleryImage of this album; without one the newest visible image is shown.
	CoverImageID *uuid.UUID `gorm:"type:uuid"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// GalleryImage is a screenshot uploaded by a member. Hidden images are seen only by staff and their uploader.
type GalleryImage struct {
	ID          uuid.UUID     `gorm:"type:uuid;default:uuid_generate_v4();primaryKey;index:idx_gallery_images_newest,priority:2"`
	MediaID     uuid.UUID     `gorm:"type:uuid;not null;uniqueIndex"`
	Media       *MediaAsset   `gorm:"foreignKey:MediaID;constraint:OnDelete:CASCADE"`
	Title       string        `gorm:"type:varchar(120);not null;default:''"`
	Description string        `gorm:"type:varchar(1000);not null;default:''"`
	AlbumID     *uuid.UUID    `gorm:"type:uuid;index"`
	Album       *GalleryAlbum `gorm:"foreignKey:AlbumID;constraint:OnDelete:SET NULL"`
	// Carriers are soft-deleted, so there is no foreign key; a deleted carrier is shown as none.
	CarrierID    *uuid.UUID `gorm:"type:uuid;index"`
	UploadedByID uuid.UUID  `gorm:"type:uuid;not null;index"`
	Hidden       bool       `gorm:"type:boolean;not null;default:false;index"`
	CreatedAt    time.Time  `gorm:"index:idx_gallery_images_newest,priority:1"`
	UpdatedAt    time.Time
}

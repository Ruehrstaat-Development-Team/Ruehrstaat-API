// Package gallery holds the rules of the screenshot gallery: who sees, uploads and changes images,
// field limits and the page cursor.
package gallery

import (
	"encoding/base64"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
)

// PageSize is the number of images per page.
const PageSize = 48

// CanSeeImage reports whether a viewer (nil: visitor) may see an image: hidden images only staff and their uploader.
func CanSeeImage(viewer *entities.User, img *entities.GalleryImage) bool {
	if !img.Hidden {
		return true
	}
	return viewer != nil && (viewer.IsStaff() || viewer.ID == img.UploadedByID)
}

// CanUpload reports whether a user may upload to the gallery: squadron members and staff.
func CanUpload(user *entities.User) bool {
	return user != nil && user.CanSeeMembersContent()
}

// CanEditImage reports whether a user may change or delete an image: its uploader and staff.
func CanEditImage(user *entities.User, img *entities.GalleryImage) bool {
	return user != nil && (user.IsStaff() || user.ID == img.UploadedByID)
}

// CanHide reports whether a user may hide or unhide images.
func CanHide(user *entities.User) bool {
	return user != nil && user.IsStaff()
}

// ImageAccess decides whether a user may change an image. It answers ErrImageNotFound for an image the
// user can't see, so a hidden image's existence isn't revealed, and ErrNotOwner for someone else's image.
func ImageAccess(user *entities.User, img *entities.GalleryImage, setsHidden bool) *errors.RstError {
	if !CanSeeImage(user, img) {
		return ErrImageNotFound
	}
	if !CanEditImage(user, img) {
		return ErrNotOwner
	}
	if setsHidden && !CanHide(user) {
		return ErrHideStaff
	}
	return nil
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// ValidateImageTitle checks an optional image title.
func ValidateImageTitle(title string) *errors.RstError {
	if runeLen(strings.TrimSpace(title)) > 120 {
		return ErrInvalidTitle
	}
	return nil
}

// ValidateDescription checks an image or album description.
func ValidateDescription(description string) *errors.RstError {
	if runeLen(strings.TrimSpace(description)) > 1000 {
		return ErrInvalidDescription
	}
	return nil
}

// ValidateAlbumTitle checks an album title, which is required.
func ValidateAlbumTitle(title string) *errors.RstError {
	if n := runeLen(strings.TrimSpace(title)); n < 1 || n > 120 {
		return ErrInvalidAlbumTitle
	}
	return nil
}

// Cursor is the position after the last image of a page; pages are ordered newest first, then by ID.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// EncodeCursor returns an opaque cursor for the frontend.
func EncodeCursor(c Cursor) string {
	raw := c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// DecodeCursor parses a cursor from EncodeCursor.
func DecodeCursor(value string) (Cursor, *errors.RstError) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	stamp, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return Cursor{}, ErrInvalidCursor
	}
	createdAt, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	parsedID, err := uuid.Parse(id)
	if err != nil {
		return Cursor{}, ErrInvalidCursor
	}
	return Cursor{CreatedAt: createdAt, ID: parsedID}, nil
}

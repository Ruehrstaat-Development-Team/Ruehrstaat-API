package gallery

import (
	"net/http"
	"strings"

	"ruehrstaat-backend/api/dtoerr"
	mediaapi "ruehrstaat-backend/api/media"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/gallery"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func publicListImages(c *gin.Context) { listImages(c, nil) }

func viewerListImages(c *gin.Context) {
	viewer, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	listImages(c, viewer)
}

// listImages answers one page of the images the viewer may see, newest first.
// Filters: `album` (an album ID, or `none` for images without one), `carrier`, and `cursor` from the previous page.
func listImages(c *gin.Context, viewer *entities.User) {
	filter, rstErr := parseImageFilter(c.Query("album"), c.Query("carrier"), c.Query("cursor"))
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	query := db.DB.WithContext(c.Request.Context()).Model(&entities.GalleryImage{}).Scopes(visibleTo(viewer), filter.apply)

	imgs := []entities.GalleryImage{}
	if err := query.Order("gallery_images.created_at DESC, gallery_images.id DESC").Limit(gallery.PageSize + 1).Find(&imgs).Error; err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	page := imagePage{}
	if len(imgs) > gallery.PageSize {
		imgs = imgs[:gallery.PageSize]
		last := imgs[len(imgs)-1]
		next := gallery.EncodeCursor(gallery.Cursor{CreatedAt: last.CreatedAt, ID: last.ID})
		page.NextCursor = &next
	}
	items, err := buildItems(db.DB.WithContext(c.Request.Context()), imgs)
	if err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	page.Items = items
	c.JSON(http.StatusOK, page)
}

// imageFilter holds the parsed filters of an image list.
type imageFilter struct {
	noAlbum   bool
	albumID   *uuid.UUID
	carrierID *uuid.UUID
	cursor    *gallery.Cursor
}

func parseImageFilter(album, carrier, cursor string) (*imageFilter, *errors.RstError) {
	f := &imageFilter{}
	var err *errors.RstError
	if album == "none" {
		f.noAlbum = true
	} else if f.albumID, err = optionalID(album); err != nil {
		return nil, err
	}
	if f.carrierID, err = optionalID(carrier); err != nil {
		return nil, err
	}
	if cursor != "" {
		parsed, err := gallery.DecodeCursor(cursor)
		if err != nil {
			return nil, err
		}
		f.cursor = &parsed
	}
	return f, nil
}

func (f *imageFilter) apply(q *gorm.DB) *gorm.DB {
	if f.noAlbum {
		q = q.Where("gallery_images.album_id IS NULL")
	}
	if f.albumID != nil {
		q = q.Where("gallery_images.album_id = ?", *f.albumID)
	}
	if f.carrierID != nil {
		q = q.Where("gallery_images.carrier_id = ?", *f.carrierID)
	}
	if f.cursor != nil {
		q = q.Where("(gallery_images.created_at, gallery_images.id) < (?, ?)", f.cursor.CreatedAt, f.cursor.ID)
	}
	return q
}

// optionalID parses an optional ID form field; empty means none.
func optionalID(value string) (*uuid.UUID, *errors.RstError) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	id, err := uuid.Parse(value)
	if err != nil {
		return nil, gallery.ErrInvalidID
	}
	return &id, nil
}

// uploadImage adds an image (multipart: `file`, and optional `title`, `description`, `albumId`, `carrierId`).
// Squadron members and staff only.
func uploadImage(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundAuth(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	if !gallery.CanUpload(user) {
		errors.ReturnWithError(c, gallery.ErrMembersOnly)
		return
	}
	if !media.Enabled() {
		errors.ReturnWithError(c, media.ErrUploadsDisabled)
		return
	}
	if err := mediaapi.ParseUploadForm(c); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	title := strings.TrimSpace(c.PostForm("title"))
	description := strings.TrimSpace(c.PostForm("description"))
	for _, check := range []*errors.RstError{gallery.ValidateImageTitle(title), gallery.ValidateDescription(description)} {
		if check != nil {
			errors.ReturnWithError(c, check)
			return
		}
	}
	albumID, rstErr := optionalID(c.PostForm("albumId"))
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	carrierID, rstErr := optionalID(c.PostForm("carrierId"))
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	// Checked before the upload is processed, so a wrong pick doesn't cost an upload; checked again when saving.
	if rstErr := checkReferences(c, db.DB.WithContext(c.Request.Context()), albumID, carrierID); rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	if err := media.CheckUploadRate(c.Request.Context(), user.ID); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	asset, rstErr := mediaapi.IngestUpload(c, user, entities.MediaPurposeGallery)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}

	img := &entities.GalleryImage{
		MediaID:      asset.ID,
		Title:        title,
		Description:  description,
		AlbumID:      albumID,
		CarrierID:    carrierID,
		UploadedByID: user.ID,
	}
	var resp *imageItem
	rstErr = transaction(c, func(tx *gorm.DB) *errors.RstError {
		if err := checkReferences(c, tx, albumID, carrierID); err != nil {
			return err
		}
		if err := tx.Create(asset).Error; err != nil {
			return internal(c, err)
		}
		if err := tx.Create(img).Error; err != nil {
			return internal(c, err)
		}
		built, err := buildItem(tx, img)
		if err != nil {
			return internal(c, err)
		}
		resp = built
		return nil
	})
	if rstErr != nil {
		media.Remove(asset.ID)
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusCreated, resp)
}

// updateImage changes an image's title, description, album or carrier (its uploader or staff),
// or hides it (staff only). `albumId` and `carrierId` take null to clear them.
func updateImage(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundAuth(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := updateImageBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if body.Title != nil {
		if err := gallery.ValidateImageTitle(*body.Title); err != nil {
			errors.ReturnWithError(c, err)
			return
		}
	}
	if body.Description != nil {
		if err := gallery.ValidateDescription(*body.Description); err != nil {
			errors.ReturnWithError(c, err)
			return
		}
	}

	var resp *imageItem
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		img, err := lockImage(c, tx, id)
		if err != nil {
			return err
		}
		// Sending the current value of `hidden` back is not a change, so owners may send the whole image.
		setsHidden := body.Hidden != nil && *body.Hidden != img.Hidden
		if err := gallery.ImageAccess(user, img, setsHidden); err != nil {
			return err
		}

		var albumID, carrierID *uuid.UUID
		if body.AlbumID.Set {
			albumID = body.AlbumID.Value
		}
		if body.CarrierID.Set {
			carrierID = body.CarrierID.Value
		}
		if err := checkReferences(c, tx, albumID, carrierID); err != nil {
			return err
		}

		updates := map[string]any{}
		if body.Title != nil {
			updates["title"] = strings.TrimSpace(*body.Title)
		}
		if body.Description != nil {
			updates["description"] = strings.TrimSpace(*body.Description)
		}
		if body.AlbumID.Set {
			updates["album_id"] = idValue(body.AlbumID.Value)
			// An image that leaves its album is no longer that album's cover.
			if img.AlbumID != nil && (body.AlbumID.Value == nil || *body.AlbumID.Value != *img.AlbumID) {
				if err := clearCover(tx, img.ID); err != nil {
					return internal(c, err)
				}
			}
		}
		if body.CarrierID.Set {
			updates["carrier_id"] = idValue(body.CarrierID.Value)
		}
		if body.Hidden != nil {
			updates["hidden"] = *body.Hidden
		}
		if len(updates) > 0 {
			if err := tx.Model(img).Updates(updates).Error; err != nil {
				return internal(c, err)
			}
		}
		if err := tx.Where("id = ?", img.ID).First(img).Error; err != nil {
			return internal(c, err)
		}
		built, buildErr := buildItem(tx, img)
		if buildErr != nil {
			return internal(c, buildErr)
		}
		resp = built
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// deleteImage removes an image and its files (its uploader or staff).
func deleteImage(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundAuth(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}

	var mediaID uuid.UUID
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		img, err := lockImage(c, tx, id)
		if err != nil {
			return err
		}
		if err := gallery.ImageAccess(user, img, false); err != nil {
			return err
		}
		mediaID = img.MediaID
		if err := clearCover(tx, img.ID); err != nil {
			return internal(c, err)
		}
		if err := tx.Delete(img).Error; err != nil {
			return internal(c, err)
		}
		if err := tx.Where("id = ?", mediaID).Delete(&entities.MediaAsset{}).Error; err != nil {
			return internal(c, err)
		}
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	media.Remove(mediaID)
	c.Status(http.StatusNoContent)
}

// clearCover unsets the image as the cover of any album.
func clearCover(tx *gorm.DB, imageID uuid.UUID) error {
	return tx.Model(&entities.GalleryAlbum{}).Where("cover_image_id = ?", imageID).Update("cover_image_id", nil).Error
}

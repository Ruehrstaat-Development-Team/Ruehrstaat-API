package gallery

import (
	"time"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/gallery"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func parseID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		errors.ReturnWithError(c, gallery.ErrInvalidID)
		return uuid.Nil, false
	}
	return id, true
}

// transaction runs fn in a transaction. fn reports domain errors as RstError; other failures become ErrInternal.
func transaction(c *gin.Context, fn func(tx *gorm.DB) *errors.RstError) *errors.RstError {
	var failure *errors.RstError
	err := db.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if e := fn(tx); e != nil {
			failure = e
			return e.Error()
		}
		return nil
	})
	if failure != nil {
		return failure
	}
	if err != nil {
		c.Error(err)
		return gallery.ErrInternal
	}
	return nil
}

// internal records a database error and returns ErrInternal.
func internal(c *gin.Context, err error) *errors.RstError {
	c.Error(err)
	return gallery.ErrInternal
}

// idValue turns an optional ID into a value for an update map: the ID, or a plain nil for NULL.
func idValue(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return *id
}

// visibleTo limits a gallery_images query to what the viewer may see (nil: visitor).
func visibleTo(viewer *entities.User) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		switch {
		case viewer == nil:
			return q.Where("gallery_images.hidden = ?", false)
		case viewer.IsStaff():
			return q
		default:
			return q.Where("(gallery_images.hidden = ? OR gallery_images.uploaded_by_id = ?)", false, viewer.ID)
		}
	}
}

// lockImage loads an image for a change.
func lockImage(c *gin.Context, tx *gorm.DB, id uuid.UUID) (*entities.GalleryImage, *errors.RstError) {
	img := &entities.GalleryImage{}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(img).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, gallery.ErrImageNotFound
		}
		return nil, internal(c, err)
	}
	return img, nil
}

func lockAlbum(c *gin.Context, tx *gorm.DB, id uuid.UUID, strength string) (*entities.GalleryAlbum, *errors.RstError) {
	album := &entities.GalleryAlbum{}
	if err := tx.Clauses(clause.Locking{Strength: strength}).Where("id = ?", id).First(album).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, gallery.ErrAlbumNotFound
		}
		return nil, internal(c, err)
	}
	return album, nil
}

// checkReferences makes sure an album and a carrier picked for an image exist. The album is locked
// against deletion until the transaction ends.
func checkReferences(c *gin.Context, tx *gorm.DB, albumID *uuid.UUID, carrierID *uuid.UUID) *errors.RstError {
	if albumID != nil {
		if _, err := lockAlbum(c, tx, *albumID, "SHARE"); err != nil {
			return err
		}
	}
	if carrierID != nil {
		var count int64
		if err := tx.Model(&entities.Carrier{}).Where("id = ?", *carrierID).Count(&count).Error; err != nil {
			return internal(c, err)
		}
		if count == 0 {
			return gallery.ErrCarrierNotFound
		}
	}
	return nil
}

func imageFor(asset *entities.MediaAsset, public bool) *imageResponse {
	if asset == nil {
		return nil
	}
	return &imageResponse{ID: asset.ID, Width: asset.Width, Height: asset.Height, URLs: media.URLsFor(asset.ID, public, time.Now())}
}

func loadAssets(tx *gorm.DB, imgs []entities.GalleryImage) (map[uuid.UUID]*entities.MediaAsset, error) {
	assets := map[uuid.UUID]*entities.MediaAsset{}
	if len(imgs) == 0 {
		return assets, nil
	}
	ids := make([]uuid.UUID, len(imgs))
	for i, img := range imgs {
		ids[i] = img.MediaID
	}
	list := []entities.MediaAsset{}
	if err := tx.Where("id IN ?", ids).Find(&list).Error; err != nil {
		return nil, err
	}
	for i := range list {
		assets[list[i].ID] = &list[i]
	}
	return assets, nil
}

// buildItems answers the images with their files, carriers and uploaders.
func buildItems(tx *gorm.DB, imgs []entities.GalleryImage) ([]imageItem, error) {
	items := make([]imageItem, len(imgs))
	if len(imgs) == 0 {
		return items, nil
	}
	assets, err := loadAssets(tx, imgs)
	if err != nil {
		return nil, err
	}

	carrierIDs := []uuid.UUID{}
	userIDs := []uuid.UUID{}
	for _, img := range imgs {
		if img.CarrierID != nil {
			carrierIDs = append(carrierIDs, *img.CarrierID)
		}
		userIDs = append(userIDs, img.UploadedByID)
	}
	carriers := map[uuid.UUID]*carrierRef{}
	if len(carrierIDs) > 0 {
		list := []entities.Carrier{}
		if err := tx.Select("id", "name", "callsign").Where("id IN ?", carrierIDs).Find(&list).Error; err != nil {
			return nil, err
		}
		for _, carrier := range list {
			carriers[carrier.ID] = &carrierRef{ID: carrier.ID, Name: carrier.Name, Callsign: carrier.Callsign}
		}
	}
	users := map[uuid.UUID]*userRef{}
	list := []entities.User{}
	if err := tx.Select("id", "cmdr_name").Where("id IN ?", userIDs).Find(&list).Error; err != nil {
		return nil, err
	}
	for _, u := range list {
		users[u.ID] = &userRef{ID: u.ID, CmdrName: u.CmdrName}
	}

	for i := range imgs {
		img := &imgs[i]
		items[i] = imageItem{
			ID:          img.ID,
			Title:       img.Title,
			Description: img.Description,
			AlbumID:     img.AlbumID,
			Uploader:    users[img.UploadedByID],
			Hidden:      img.Hidden,
			CreatedAt:   img.CreatedAt,
			UpdatedAt:   img.UpdatedAt,
			Image:       imageFor(assets[img.MediaID], !img.Hidden),
		}
		if img.CarrierID != nil {
			items[i].Carrier = carriers[*img.CarrierID]
		}
	}
	return items, nil
}

func buildItem(tx *gorm.DB, img *entities.GalleryImage) (*imageItem, error) {
	items, err := buildItems(tx, []entities.GalleryImage{*img})
	if err != nil {
		return nil, err
	}
	return &items[0], nil
}

// buildAlbums answers albums with the number of images the viewer may see and a cover: the chosen image
// when the viewer may see it, otherwise the album's newest visible image.
func buildAlbums(tx *gorm.DB, albums []entities.GalleryAlbum, viewer *entities.User) ([]albumResponse, error) {
	out := make([]albumResponse, len(albums))
	if len(albums) == 0 {
		return out, nil
	}
	albumIDs := make([]uuid.UUID, len(albums))
	coverIDs := []uuid.UUID{}
	for i, album := range albums {
		albumIDs[i] = album.ID
		if album.CoverImageID != nil {
			coverIDs = append(coverIDs, *album.CoverImageID)
		}
	}

	type countRow struct {
		AlbumID uuid.UUID
		Count   int64
	}
	rows := []countRow{}
	if err := tx.Model(&entities.GalleryImage{}).Scopes(visibleTo(viewer)).
		Select("gallery_images.album_id, count(*) AS count").
		Where("gallery_images.album_id IN ?", albumIDs).
		Group("gallery_images.album_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	counts := map[uuid.UUID]int64{}
	for _, row := range rows {
		counts[row.AlbumID] = row.Count
	}

	chosen := map[uuid.UUID]*entities.GalleryImage{}
	if len(coverIDs) > 0 {
		list := []entities.GalleryImage{}
		if err := tx.Scopes(visibleTo(viewer)).Where("gallery_images.id IN ?", coverIDs).Find(&list).Error; err != nil {
			return nil, err
		}
		for i := range list {
			chosen[list[i].ID] = &list[i]
		}
	}
	newest := []entities.GalleryImage{}
	if err := tx.Model(&entities.GalleryImage{}).Scopes(visibleTo(viewer)).
		Select("DISTINCT ON (gallery_images.album_id) gallery_images.*").
		Where("gallery_images.album_id IN ?", albumIDs).
		Order("gallery_images.album_id, gallery_images.created_at DESC, gallery_images.id DESC").
		Find(&newest).Error; err != nil {
		return nil, err
	}
	newestByAlbum := map[uuid.UUID]*entities.GalleryImage{}
	for i := range newest {
		newestByAlbum[*newest[i].AlbumID] = &newest[i]
	}

	covers := make([]*entities.GalleryImage, len(albums))
	coverImgs := []entities.GalleryImage{}
	for i, album := range albums {
		if album.CoverImageID != nil {
			covers[i] = chosen[*album.CoverImageID]
		}
		if covers[i] == nil {
			covers[i] = newestByAlbum[album.ID]
		}
		if covers[i] != nil {
			coverImgs = append(coverImgs, *covers[i])
		}
	}
	assets, err := loadAssets(tx, coverImgs)
	if err != nil {
		return nil, err
	}

	for i := range albums {
		album := &albums[i]
		out[i] = albumResponse{
			ID:          album.ID,
			Title:       album.Title,
			Description: album.Description,
			ImageCount:  counts[album.ID],
			CreatedAt:   album.CreatedAt,
			UpdatedAt:   album.UpdatedAt,
		}
		if album.CoverImageID != nil && chosen[*album.CoverImageID] != nil {
			out[i].CoverImageID = album.CoverImageID
		}
		if cover := covers[i]; cover != nil {
			out[i].Cover = imageFor(assets[cover.MediaID], !cover.Hidden)
		}
	}
	return out, nil
}

func buildAlbum(tx *gorm.DB, album *entities.GalleryAlbum, viewer *entities.User) (*albumResponse, error) {
	out, err := buildAlbums(tx, []entities.GalleryAlbum{*album}, viewer)
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

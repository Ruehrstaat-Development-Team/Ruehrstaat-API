package gallery

import (
	"net/http"
	"strings"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/gallery"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func publicListAlbums(c *gin.Context) { listAlbums(c, nil) }

func viewerListAlbums(c *gin.Context) {
	viewer, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	listAlbums(c, viewer)
}

// listAlbums answers every album by title, with the number of images and a cover the viewer may see.
func listAlbums(c *gin.Context, viewer *entities.User) {
	tx := db.DB.WithContext(c.Request.Context())
	albums := []entities.GalleryAlbum{}
	if err := tx.Order("title ASC, id ASC").Find(&albums).Error; err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	out, err := buildAlbums(tx, albums, viewer)
	if err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	c.JSON(http.StatusOK, out)
}

func createAlbum(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	body := createAlbumBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	for _, check := range []*errors.RstError{gallery.ValidateAlbumTitle(body.Title), gallery.ValidateDescription(body.Description)} {
		if check != nil {
			errors.ReturnWithError(c, check)
			return
		}
	}

	album := &entities.GalleryAlbum{Title: strings.TrimSpace(body.Title), Description: strings.TrimSpace(body.Description)}
	tx := db.DB.WithContext(c.Request.Context())
	if err := tx.Create(album).Error; err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	resp, err := buildAlbum(tx, album, user)
	if err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	c.JSON(http.StatusCreated, resp)
}

// updateAlbum changes an album's title, description or cover (an image of the album; null clears it). Staff only.
func updateAlbum(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := updateAlbumBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if body.Title != nil {
		if err := gallery.ValidateAlbumTitle(*body.Title); err != nil {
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

	var resp *albumResponse
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		album, err := lockAlbum(c, tx, id, "UPDATE")
		if err != nil {
			return err
		}
		updates := map[string]any{}
		if body.Title != nil {
			updates["title"] = strings.TrimSpace(*body.Title)
		}
		if body.Description != nil {
			updates["description"] = strings.TrimSpace(*body.Description)
		}
		if body.CoverImageID.Set {
			if cover := body.CoverImageID.Value; cover != nil {
				img := &entities.GalleryImage{}
				if err := tx.Where("id = ?", *cover).First(img).Error; err != nil {
					if err == gorm.ErrRecordNotFound {
						return gallery.ErrImageNotFound
					}
					return internal(c, err)
				}
				if img.AlbumID == nil || *img.AlbumID != album.ID {
					return gallery.ErrCoverNotInAlbum
				}
			}
			updates["cover_image_id"] = idValue(body.CoverImageID.Value)
		}
		if len(updates) > 0 {
			if err := tx.Model(album).Updates(updates).Error; err != nil {
				return internal(c, err)
			}
		}
		if err := tx.Where("id = ?", album.ID).First(album).Error; err != nil {
			return internal(c, err)
		}
		built, buildErr := buildAlbum(tx, album, user)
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

// deleteAlbum removes an album; its images stay in the gallery without an album. Staff only.
func deleteAlbum(c *gin.Context) {
	if _, authErr := auth.RequireSessionBoundStaff(c); authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		album, err := lockAlbum(c, tx, id, "UPDATE")
		if err != nil {
			return err
		}
		if err := tx.Model(&entities.GalleryImage{}).Where("album_id = ?", album.ID).Update("album_id", nil).Error; err != nil {
			return internal(c, err)
		}
		if err := tx.Delete(album).Error; err != nil {
			return internal(c, err)
		}
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.Status(http.StatusNoContent)
}

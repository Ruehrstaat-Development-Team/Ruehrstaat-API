package media

import (
	"mime"
	"net/http"
	"time"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/media/quota", getUploadQuota)
	api.GET("/media/:id/:variant", getMedia)
}

// getUploadQuota tells the signed-in user how many uploads are left this hour (admins: unlimited),
// so a batch that would run into the limit can be refused before it starts.
func getUploadQuota(c *gin.Context) {
	user, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, media.QuotaFor(c.Request.Context(), user))
}

// getMedia serves an image size. Without a valid signature only public images are served;
// anything else answers 404, so the response does not reveal that a hidden image exists.
func getMedia(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		errors.ReturnWithError(c, media.ErrInvalidMediaID)
		return
	}
	variant, ok := media.ParseVariant(c.Param("variant"))
	if !ok {
		errors.ReturnWithError(c, media.ErrInvalidVariant)
		return
	}

	tx := db.DB.WithContext(c.Request.Context())
	asset := entities.MediaAsset{}
	if res := tx.Where("id = ?", id).First(&asset); res.Error != nil {
		if res.Error == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, media.ErrMediaNotFound)
			return
		}
		c.Error(res.Error)
		errors.ReturnWithError(c, media.ErrMediaStorage)
		return
	}

	signed := c.Query("sig") != ""
	if signed {
		if !media.Verify(id, c.Query("exp"), c.Query("sig"), time.Now()) {
			errors.ReturnWithError(c, media.ErrMediaNotFound)
			return
		}
	} else {
		public, err := media.IsPublic(tx, &asset)
		if err != nil {
			c.Error(err)
			errors.ReturnWithError(c, media.ErrMediaStorage)
			return
		}
		if !public {
			errors.ReturnWithError(c, media.ErrMediaNotFound)
			return
		}
	}

	path, contentType := media.FilePath(&asset, variant)
	header := c.Writer.Header()
	header.Set("Content-Type", contentType)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'")
	header.Set("Cross-Origin-Resource-Policy", "cross-origin")
	if signed {
		header.Set("Cache-Control", "private, max-age=3600")
	} else {
		header.Set("Cache-Control", "public, max-age=3600")
	}
	if variant == media.VariantOriginal && asset.OriginalName != "" {
		header.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": asset.OriginalName}))
	}
	http.ServeFile(c.Writer, c.Request, path)
}

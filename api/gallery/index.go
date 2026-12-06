package gallery

import (
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func RegisterRoutes(api *gin.RouterGroup) {
	public := api.Group("/public/gallery")
	public.GET("/images", publicListImages)
	public.GET("/albums", publicListAlbums)

	galleryApi := api.Group("/gallery")
	galleryApi.GET("/images", viewerListImages)
	galleryApi.POST("/images", uploadImage)
	galleryApi.PATCH("/images/:id", updateImage)
	galleryApi.DELETE("/images/:id", deleteImage)
	galleryApi.GET("/albums", viewerListAlbums)
	galleryApi.POST("/albums", createAlbum)
	galleryApi.PATCH("/albums/:id", updateAlbum)
	galleryApi.DELETE("/albums/:id", deleteAlbum)

	// Images that aren't hidden are served without a signature.
	media.RegisterPublicResolver(entities.MediaPurposeGallery, func(tx *gorm.DB, mediaID uuid.UUID) (bool, error) {
		var count int64
		err := tx.Model(&entities.GalleryImage{}).Where("media_id = ? AND hidden = ?", mediaID, false).Count(&count).Error
		return count > 0, err
	})
}

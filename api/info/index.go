package info

import (
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func RegisterRoutes(api *gin.RouterGroup) {
	public := api.Group("/public/info")
	public.GET("/documents", publicListDocuments)
	public.GET("/documents/:id", publicGetDocument)

	infoApi := api.Group("/info")
	infoApi.GET("/documents", viewerListDocuments)
	infoApi.GET("/documents/:id", viewerGetDocument)
	infoApi.POST("/documents", createDocument)
	infoApi.POST("/import", importDocuments)
	infoApi.PATCH("/documents/:id", updateDocument)
	infoApi.DELETE("/documents/:id", deleteDocument)
	infoApi.POST("/documents/:id/blocks", createBlock)
	infoApi.PATCH("/documents/:id/blocks/:blockId", updateBlock)
	infoApi.POST("/documents/:id/blocks/:blockId/move", moveBlock)
	infoApi.DELETE("/documents/:id/blocks/:blockId", deleteBlock)
	infoApi.PUT("/documents/:id/blocks/:blockId/image", uploadBlockImage)

	// Images of public documents are served without a signature.
	media.RegisterPublicResolver(entities.MediaPurposeInfo, func(tx *gorm.DB, mediaID uuid.UUID) (bool, error) {
		var count int64
		err := tx.Model(&entities.InfoBlock{}).
			Joins("JOIN info_documents ON info_documents.id = info_blocks.document_id").
			Where("info_blocks.media_id = ? AND info_documents.visibility = ?", mediaID, entities.InfoVisibilityPublic).
			Count(&count).Error
		return count > 0, err
	})
}

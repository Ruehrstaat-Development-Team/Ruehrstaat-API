package api

import (
	"ruehrstaat-backend/api/auth"
	"ruehrstaat-backend/api/carrier"
	"ruehrstaat-backend/api/colonisation"
	"ruehrstaat-backend/api/gallery"
	"ruehrstaat-backend/api/info"
	"ruehrstaat-backend/api/media"
	"ruehrstaat-backend/api/moria"
	"ruehrstaat-backend/api/public"
	"ruehrstaat-backend/api/users"

	"github.com/gin-gonic/gin"
)

func RegisterRoutes(router *gin.RouterGroup) {
	api := router.Group("/v1")

	api.GET("/health", healthCheck)

	auth.RegisterRoutes(api)
	users.RegisterRoutes(api)
	public.RegisterRoutes(api)
	carrier.RegisterRoutes(api)
	moria.RegisterRoutes(api)
	media.RegisterRoutes(api)
	info.RegisterRoutes(api)
	gallery.RegisterRoutes(api)
	colonisation.RegisterRoutes(api)
}

func healthCheck(c *gin.Context) {
	c.JSON(200, gin.H{"message": "OK"})
}

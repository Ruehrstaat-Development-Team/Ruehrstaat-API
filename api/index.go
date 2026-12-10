package api

import (
	"ruehrstaat-backend/api/auth"
	"ruehrstaat-backend/api/carrier"
	"ruehrstaat-backend/api/gallery"
	"ruehrstaat-backend/api/info"
	"ruehrstaat-backend/api/logistics"
	"ruehrstaat-backend/api/media"
	"ruehrstaat-backend/api/moria"
	"ruehrstaat-backend/api/public"
	"ruehrstaat-backend/api/timetable"
	"ruehrstaat-backend/api/users"
	authpkg "ruehrstaat-backend/auth"

	"github.com/gin-gonic/gin"
)

func RegisterRoutes(router *gin.RouterGroup) {
	api := router.Group("/v1")
	// Writes carrying the refresh cookie must come from the website; every request gets its access token's session.
	api.Use(authpkg.OriginGuard(), authpkg.Middleware)

	api.GET("/health", healthCheck)

	auth.RegisterRoutes(api)
	users.RegisterRoutes(api)
	public.RegisterRoutes(api)
	carrier.RegisterRoutes(api)
	moria.RegisterRoutes(api)
	media.RegisterRoutes(api)
	info.RegisterRoutes(api)
	gallery.RegisterRoutes(api)
	logistics.RegisterRoutes(api)
	timetable.RegisterRoutes(api)
}

func healthCheck(c *gin.Context) {
	c.JSON(200, gin.H{"message": "OK"})
}

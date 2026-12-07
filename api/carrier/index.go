package carrier

import (
	"net/http"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/logging"
	"ruehrstaat-backend/services/carrier"
	"strings"

	"github.com/gin-gonic/gin"
)

var log = logging.Logger{Package: "api/carrier"}

func RegisterRoutes(api *gin.RouterGroup) {
	carrierApi := api.Group("/carrier")
	carrierApi.Use(carrierTokenAuthMiddleware())

	carrierApi.GET("/", getAllCarriers)
	carrierApi.GET("/:id", getCarrier)
	carrierApi.POST("/", createCarrier)
	carrierApi.PUT("/:id", updateCarrierOverride)
	carrierApi.PATCH("/:id", updateCarrier)
	carrierApi.HEAD("/:id", checkIfEditedSince)
	carrierApi.GET("/:id/cargo", getCarrierCargo)
	carrierApi.PUT("/:id/cargo", countCarrierCargo)

	carrierApi.GET("/service", getAllServices)
	carrierApi.GET("/service/:name", getCarrierService)

	carrierApi.GET("/category", GetCategories)
	carrierApi.GET("/docking", GetDockingAccesses)

	connectorApi := carrierApi.Group("/connector")
	connectorApi.PUT("/jump", carrierJump)
	connectorApi.PUT("/access", updateCarrierDockingAccess)
	connectorApi.PUT("/service", updateCarrierService)
	connectorApi.PUT("/seen", carrierSeen)
	connectorApi.PUT("/market", carrierMarket)
	connectorApi.PUT("/trade", carrierTrade)
	connectorApi.PUT("/transfer", carrierCargoTransfer)
	connectorApi.PUT("/stats", carrierStats)
	connectorApi.PUT("/fuel", carrierFuel)
	connectorApi.PUT("/finance", carrierFinance)

}

func carrierTokenAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// check if "X-RST-User-Id" and "X-RST-Token" headers are set
		if c.GetHeader("X-RST-User-Id") != "" {
			token := auth.AuthenticateApiToken(c)
			if token == nil {
				errors.MiddlewareAbortWithError(c, carrier.ErrUnauthorized)
				return
			}

			c.Set("token", token)

			user := &entities.User{}
			if res := db.DB.Where("id = ?", &token.UserID).First(user); res.Error != nil {
				errors.MiddlewareAbortWithError(c, carrier.ErrUnauthorized)
				return
			}

			c.Set("user", user)
		} else {
			current, authErr := auth.RequireSessionBoundAuth(c)
			if authErr == nil {
				c.Set("user", current)
				return
			}

			// A linked desktop app may read carriers and use the connector, nothing else.
			desktopUser, session, desktopErr := auth.RequireDesktopAuth(c)
			if desktopErr != nil {
				errors.MiddlewareAbortWithError(c, carrier.ErrUnauthorized)
				return
			}
			if !desktopRouteAllowed(c) {
				errors.MiddlewareAbortWithError(c, carrier.ErrForbidden)
				return
			}

			c.Set("user", desktopUser)
			c.Set(desktopSessionKey, session)
		}
	}
}

const desktopSessionKey = "desktopSession"

func desktopRouteAllowed(c *gin.Context) bool {
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPut:
		return strings.Contains(c.FullPath(), "/carrier/connector/")
	}
	return false
}

func desktopSessionFrom(c *gin.Context) *entities.RefreshToken {
	if value, ok := c.Get(desktopSessionKey); ok {
		if session, ok := value.(*entities.RefreshToken); ok {
			return session
		}
	}
	return nil
}

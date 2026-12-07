// Package colonisation serves the squadron's colonisation projects: what a construction site
// needs, and how much of it is handed in, on the project's carriers and in its commanders'
// ships. The desktop app reports construction sites and ship cargo through the connector routes.
package colonisation

import (
	"ruehrstaat-backend/logging"

	"github.com/gin-gonic/gin"
)

var log = logging.Logger{Package: "api/colonisation"}

func RegisterRoutes(api *gin.RouterGroup) {
	group := api.Group("/colonisation")

	// Website: squadron members.
	group.GET("/projects", listProjects)
	group.POST("/projects", createProject)
	group.GET("/projects/:id", getProject)
	group.PATCH("/projects/:id", updateProject)
	group.DELETE("/projects/:id", deleteProject)
	group.PUT("/projects/:id/participants/me", joinProject)
	group.DELETE("/projects/:id/participants/me", leaveProject)
	group.PUT("/projects/:id/carriers/:carrierId", addCarrier)
	group.DELETE("/projects/:id/carriers/:carrierId", removeCarrier)
	group.GET("/projects/:id/live", liveProject)
	group.GET("/sites", listSites)

	// Desktop app: any signed-in commander reports what their journal shows.
	group.PUT("/connector/depot", connectorDepot)
	group.PUT("/connector/cargo", connectorCargo)
}

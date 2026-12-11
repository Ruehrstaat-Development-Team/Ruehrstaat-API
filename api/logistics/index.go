// Package logistics serves the squadron's logistics operations: carriers and commanders hauling
// for a construction site, an event, a community goal, a trade run, mining or a carrier's own
// supply. It shows what each operation needs, how much is delivered, on the carriers and in
// the commanders' ships, and where the carriers are. The desktop app reports construction
// sites and ship cargo through the connector routes.
package logistics

import (
	"ruehrstaat-backend/logging"

	"github.com/gin-gonic/gin"
)

var log = logging.Logger{Package: "api/logistics"}

func RegisterRoutes(api *gin.RouterGroup) {
	group := api.Group("/logistics")

	// Website: squadron members.
	group.GET("/operations", listOperations)
	group.POST("/operations", createOperation)
	group.GET("/operations/:id", getOperation)
	group.PATCH("/operations/:id", updateOperation)
	group.DELETE("/operations/:id", deleteOperation)
	group.PUT("/operations/:id/phase", movePhase)
	group.PUT("/operations/:id/participants/me", joinOperation)
	group.DELETE("/operations/:id/participants/me", leaveOperation)
	group.PUT("/operations/:id/carriers/:carrierId", addCarrier)
	group.DELETE("/operations/:id/carriers/:carrierId", removeCarrier)
	group.PUT("/operations/:id/carriers/:carrierId/route", linkRoute)
	group.GET("/operations/:id/live", liveOperation)
	group.GET("/sites", listSites)
	group.GET("/goals", listGoals)

	// Desktop app: any signed-in commander reports what their journal shows.
	group.PUT("/connector/depot", connectorDepot)
	group.PUT("/connector/cargo", connectorCargo)
	group.PUT("/connector/sale", connectorSale)
	group.PUT("/connector/goals", connectorGoals)

	// The paths desktop apps from before the rename still use.
	old := api.Group("/colonisation")
	old.PUT("/connector/depot", connectorDepot)
	old.PUT("/connector/cargo", connectorCargo)
}

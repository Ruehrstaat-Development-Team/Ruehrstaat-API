// Package timetable serves carriers' timetables: routes plotted by spansh, shown like a
// railway timetable with planned and forecast times. Everyone may read them; the carrier's
// owner and admins import and plan them.
package timetable

import (
	"time"

	"ruehrstaat-backend/api/live"

	"github.com/gin-gonic/gin"
)

// now is the clock; tests set it.
var now = time.Now

// Public streams need no sign-in: a few per visitor.
var publicStreams = &live.Limit{PerIP: 4}

func RegisterRoutes(api *gin.RouterGroup) {
	public := api.Group("/public/timetables")
	public.GET("", publicBoard)
	public.GET("/live", liveBoard)
	public.GET("/:id", publicTimetable)
	public.GET("/:id/live", liveTimetable)

	group := api.Group("/timetables")
	group.GET("/carriers", importableCarriers)
	group.GET("/systems", findSystems)
	group.POST("/plots", plotRoute)
	group.GET("/plots/:job", getPlot)
	group.POST("", importTimetable)
	group.GET("/:id", getTimetable)
	group.PATCH("/:id", updateTimetable)
	group.DELETE("/:id", deleteTimetable)
	group.PATCH("/:id/stops/:position", updateStop)
	group.POST("/:id/notices", addNotice)
	group.DELETE("/:id/notices/:noticeId", clearNotice)
}

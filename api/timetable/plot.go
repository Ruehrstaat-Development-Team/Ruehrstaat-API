package timetable

import (
	"context"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	carriers "ruehrstaat-backend/services/carrier"
	"ruehrstaat-backend/services/timetable"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// What a user may have spansh do in an hour. Spansh is run by a volunteer and all our requests
// reach it from this server.
const (
	plotsPerHour    = 30
	searchesPerHour = 600
)

// withinRate counts a request against the user's hourly limit. Without Redis nothing is limited.
func withinRate(ctx context.Context, kind string, user *entities.User, limit int64) bool {
	if cache.Redis == nil {
		return true
	}
	key := "timetable:" + kind + ":" + user.ID.String()
	count, err := cache.Redis.Incr(ctx, key).Result()
	if err != nil {
		return true
	}
	if count == 1 {
		_ = cache.Redis.Expire(ctx, key, time.Hour).Err()
	}
	return count <= limit
}

// GET /timetables/systems: ?q= lists systems whose names start with it, ?at= names the system a
// carrier's location (a system or one of its bodies) lies in.
func findSystems(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	text, at := strings.TrimSpace(c.Query("q")), strings.TrimSpace(c.Query("at"))
	asked := text
	if at != "" {
		asked = at
	}
	if n := utf8.RuneCountInString(asked); n < 2 || n > 128 {
		c.JSON(http.StatusOK, []string{})
		return
	}
	if !withinRate(c.Request.Context(), "searches", user, searchesPerHour) {
		errors.ReturnWithError(c, timetable.ErrTooManyPlots)
		return
	}
	names := []string{}
	var rstErr *errors.RstError
	if at != "" {
		var system string
		if system, rstErr = timetable.SystemAt(c.Request.Context(), at); system != "" {
			names = append(names, system)
		}
	} else {
		names, rstErr = timetable.SearchSystems(c.Request.Context(), text)
	}
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusOK, names)
}

type plotDto struct {
	CarrierID string `json:"carrierId" binding:"required"`
	// The start and the destinations, in order.
	Systems      []string `json:"systems" binding:"required"`
	CapacityUsed int      `json:"capacityUsed"`
}

// POST /timetables/plots: have spansh plot a route for a carrier. GET /timetables/plots/:job
// tells when it is done; POST /timetables then imports the job like a results link.
func plotRoute(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	dto := plotDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	carrierID, err := uuid.Parse(dto.CarrierID)
	if err != nil {
		errors.ReturnWithError(c, timetable.ErrInvalidID)
		return
	}
	cr := &entities.Carrier{}
	if err := db.DB.Where("id = ?", carrierID).First(cr).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, timetable.ErrCarrierNotFound)
		} else {
			internal(c, err)
		}
		return
	}
	if !carriers.CanManageCarrier(user, cr) {
		errors.ReturnWithError(c, timetable.ErrNotOwner)
		return
	}
	systems, rstErr := timetable.PlotSystems(dto.Systems)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	if dto.CapacityUsed < 0 || dto.CapacityUsed > timetable.CarrierCapacity {
		errors.ReturnWithError(c, timetable.ErrInvalidCapacity)
		return
	}
	if !withinRate(c.Request.Context(), "plots", user, plotsPerHour) {
		errors.ReturnWithError(c, timetable.ErrTooManyPlots)
		return
	}
	job, rstErr := timetable.PlotSpansh(c.Request.Context(), systems, dto.CapacityUsed)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"job": job})
}

// plotView is a route spansh is plotting or has plotted.
type plotView struct {
	Job   string `json:"job"`
	Ready bool   `json:"ready"`
	// Once ready: the start, the destinations, and the route's totals.
	Systems     []string `json:"systems"`
	Jumps       int      `json:"jumps"`
	Distance    float64  `json:"distance"`
	TritiumUsed int      `json:"tritiumUsed"`
}

// GET /timetables/plots/:job
func getPlot(c *gin.Context) {
	if _, ok := signedIn(c); !ok {
		return
	}
	job, ok := timetable.SpanshJob(c.Param("job"))
	if !ok {
		errors.ReturnWithError(c, timetable.ErrInvalidLink)
		return
	}
	view := plotView{Job: job, Systems: []string{}}
	data, rstErr := timetable.FetchSpansh(c.Request.Context(), job)
	var route *timetable.Route
	if rstErr == nil {
		route, rstErr = timetable.ParseSpansh(data)
	}
	switch {
	case rstErr == timetable.ErrRouteNotReady:
	case rstErr != nil:
		errors.ReturnWithError(c, rstErr)
		return
	default:
		view.Ready = true
		view.Distance, view.Jumps, view.TritiumUsed = route.Totals()
		for i, stop := range route.Stops {
			if i == 0 || stop.Waypoint || i == len(route.Stops)-1 {
				view.Systems = append(view.Systems, stop.Name)
			}
		}
	}
	c.JSON(http.StatusOK, view)
}

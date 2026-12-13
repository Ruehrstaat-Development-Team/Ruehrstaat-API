package timetable

import (
	"net/http"

	"ruehrstaat-backend/api/live"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/timetable"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func parseID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		errors.ReturnWithError(c, timetable.ErrInvalidID)
		return uuid.Nil, false
	}
	return id, true
}

func internal(c *gin.Context, err error) {
	c.Error(err)
	errors.ReturnWithError(c, timetable.ErrInternal)
}

// findRoute loads a timetable or answers 404.
func findRoute(c *gin.Context, tx *gorm.DB, id uuid.UUID) (*entities.CarrierRoute, bool) {
	route := &entities.CarrierRoute{}
	if err := tx.Where("id = ?", id).First(route).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, timetable.ErrTimetableNotFound)
		} else {
			internal(c, err)
		}
		return nil, false
	}
	return route, true
}

// respond answers with the timetable as viewer sees it.
func respond(c *gin.Context, status int, id uuid.UUID, viewer *entities.User) {
	route, ok := findRoute(c, db.DB, id)
	if !ok {
		return
	}
	view, err := timetable.LoadView(db.DB, route, viewer, now())
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(status, view)
}

// GET /public/timetables: the departures board. ?carrier=<id> lists one carrier's timetables,
// ?status=all older ones too.
func publicBoard(c *gin.Context) {
	filter := timetable.BoardFilter{All: c.Query("status") == "all"}
	if value := c.Query("carrier"); value != "" {
		id, err := uuid.Parse(value)
		if err != nil {
			errors.ReturnWithError(c, timetable.ErrInvalidID)
			return
		}
		filter.Carrier = &id
	}
	board, err := timetable.LoadBoard(db.DB, filter, now())
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, board)
}

// GET /public/timetables/:id: a timetable as visitors see it.
func publicTimetable(c *gin.Context) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	respond(c, http.StatusOK, id, nil)
}

// GET /timetables/:id: a timetable as the signed-in user sees it; owners and admins get the
// restock notes and may edit.
func getTimetable(c *gin.Context) {
	user, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	respond(c, http.StatusOK, id, user)
}

// GET /public/timetables/live: Server-Sent Events for the departures board.
func liveBoard(c *gin.Context) {
	live.Serve(c, timetable.BoardKey, publicStreams)
}

// GET /public/timetables/:id/live: Server-Sent Events for one timetable.
func liveTimetable(c *gin.Context) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	if _, ok := findRoute(c, db.DB, id); !ok {
		return
	}
	live.Serve(c, id, publicStreams)
}

type carrierChoice struct {
	ID              uuid.UUID  `json:"id"`
	Name            string     `json:"name"`
	Callsign        string     `json:"callsign"`
	CurrentLocation string     `json:"currentLocation"`
	ActiveTimetable *uuid.UUID `json:"activeTimetable"`
	// Space taken (t), null until the owner's app reported it.
	UsedCapacity *int `json:"usedCapacity"`
}

// GET /timetables/carriers: the carriers the user may import a timetable for (their own; all
// for admins), with the timetable each has active.
func importableCarriers(c *gin.Context) {
	user, rstErr := auth.RequireSessionBoundAuth(c)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	query := db.DB.Model(&entities.Carrier{}).Order("name ASC")
	if !user.IsAdmin {
		query = query.Where("owner_id = ?", user.ID)
	}
	var list []entities.Carrier
	if err := query.Find(&list).Error; err != nil {
		internal(c, err)
		return
	}
	out := make([]carrierChoice, 0, len(list))
	ids := make([]uuid.UUID, 0, len(list))
	for _, cr := range list {
		out = append(out, carrierChoice{ID: cr.ID, Name: cr.Name, Callsign: cr.Callsign, CurrentLocation: cr.CurrentLocation, UsedCapacity: cr.UsedSpace()})
		ids = append(ids, cr.ID)
	}
	if len(ids) > 0 {
		var active []entities.CarrierRoute
		if err := db.DB.Where("carrier_id IN ? AND status = ?", ids, entities.RouteActive).Find(&active).Error; err != nil {
			internal(c, err)
			return
		}
		byCarrier := map[uuid.UUID]uuid.UUID{}
		for _, r := range active {
			byCarrier[r.CarrierID] = r.ID
		}
		for i := range out {
			if id, ok := byCarrier[out[i].ID]; ok {
				out[i].ActiveTimetable = &id
			}
		}
	}
	c.JSON(http.StatusOK, out)
}

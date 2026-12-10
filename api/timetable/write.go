package timetable

import (
	"bytes"
	"encoding/json"
	stdErrors "errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	carriers "ruehrstaat-backend/services/carrier"
	"ruehrstaat-backend/services/timetable"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// failure carries an API error out of a transaction.
type failure struct{ err *errors.RstError }

func (f failure) Error() string { return f.err.Message() }

// signedIn answers 401 for visitors.
func signedIn(c *gin.Context) (*entities.User, bool) {
	user, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return nil, false
	}
	return user, true
}

// editRoute runs change on the timetable under its row lock, when user may edit it. On
// failure the error response is written.
func editRoute(c *gin.Context, user *entities.User, id uuid.UUID, change func(tx *gorm.DB, route *entities.CarrierRoute, stops []entities.CarrierRouteStop) error) bool {
	err := db.DB.Transaction(func(tx *gorm.DB) error {
		route, stops, err := timetable.LockRoute(tx, id)
		if err != nil {
			return err
		}
		if route == nil {
			return failure{timetable.ErrTimetableNotFound}
		}
		cr := &entities.Carrier{}
		if err := tx.Where("id = ?", route.CarrierID).First(cr).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return failure{timetable.ErrTimetableNotFound}
			}
			return err
		}
		if !carriers.CanManageCarrier(user, cr) {
			return failure{timetable.ErrNotOwner}
		}
		return change(tx, route, stops)
	})
	if err != nil {
		var f failure
		if stdErrors.As(err, &f) {
			errors.ReturnWithError(c, f.err)
		} else {
			internal(c, err)
		}
		return false
	}
	return true
}

// optionalTime reads a JSON field that may be missing (keep), null (clear) or a time.
type optionalTime struct {
	set   bool
	value *time.Time
}

func (o *optionalTime) UnmarshalJSON(data []byte) error {
	o.set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.value = nil
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(data, &t); err != nil {
		return err
	}
	t = t.UTC().Truncate(time.Second)
	o.value = &t
	return nil
}

func validName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	return name, n >= 1 && n <= 120
}

type importDto struct {
	CarrierID string `json:"carrierId" binding:"required"`
	// The export file's JSON (an object, or the file's text as a string), or a results link.
	Spansh    json.RawMessage `json:"spansh"`
	SpanshURL string          `json:"spanshUrl"`
	DepartAt  *time.Time      `json:"departAt"`
	Name      string          `json:"name"`
}

// POST /timetables: import a spansh route as the carrier's timetable. A timetable the carrier
// had active until now is replaced.
func importTimetable(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, timetable.MaxExportBytes+64<<10)
	dto := importDto{}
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

	var data []byte
	switch raw := bytes.TrimSpace(dto.Spansh); {
	case len(raw) > 0 && !bytes.Equal(raw, []byte("null")):
		data = raw
		var text string
		if raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
			data = []byte(text)
		}
	case strings.TrimSpace(dto.SpanshURL) != "":
		job, ok := timetable.SpanshJob(dto.SpanshURL)
		if !ok {
			errors.ReturnWithError(c, timetable.ErrInvalidLink)
			return
		}
		fetched, rstErr := timetable.FetchSpansh(c.Request.Context(), job)
		if rstErr != nil {
			errors.ReturnWithError(c, rstErr)
			return
		}
		data = fetched
	default:
		errors.ReturnWithError(c, timetable.ErrNoRouteOrLink)
		return
	}
	plotted, rstErr := timetable.ParseSpansh(data)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	name := dto.Name
	if strings.TrimSpace(name) == "" {
		name = plotted.Stops[0].Name + " → " + plotted.Stops[len(plotted.Stops)-1].Name
	}
	name, ok = validName(name)
	if !ok {
		errors.ReturnWithError(c, timetable.ErrInvalidName)
		return
	}

	var route *entities.CarrierRoute
	var replaced *uuid.UUID
	if err := db.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		route, replaced, err = timetable.Create(tx, cr.ID, plotted, name, dto.DepartAt, user.ID, now())
		return err
	}); err != nil {
		internal(c, err)
		return
	}
	ids := []uuid.UUID{route.ID}
	if replaced != nil {
		ids = append(ids, *replaced)
	}
	timetable.NotifyRoutes(c.Request.Context(), ids...)
	respond(c, http.StatusCreated, route.ID, user)
}

type updateDto struct {
	Name     *string      `json:"name"`
	DepartAt optionalTime `json:"departAt"`
	// "archived" puts the timetable away; "active" takes it up again (replacing the carrier's
	// active one).
	Status *string `json:"status"`
}

// PATCH /timetables/:id: rename, set the departure, archive or reactivate.
func updateTimetable(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	dto := updateDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	notify := []uuid.UUID{id}
	t := now()
	ok = editRoute(c, user, id, func(tx *gorm.DB, route *entities.CarrierRoute, stops []entities.CarrierRouteStop) error {
		updates := map[string]any{"updated_at": t.UTC()}
		if dto.Name != nil {
			name, ok := validName(*dto.Name)
			if !ok {
				return failure{timetable.ErrInvalidName}
			}
			updates["name"] = name
		}
		replan := false
		if dto.DepartAt.set {
			if timetable.DepartureLocked(stops) {
				return failure{timetable.ErrDepartureLocked}
			}
			route.DepartAt = dto.DepartAt.value
			updates["depart_at"] = dto.DepartAt.value
			replan = true
		}
		if dto.Status != nil {
			status := entities.RouteStatus(*dto.Status)
			switch {
			case status == route.Status:
			case status == entities.RouteArchived:
				updates["status"], updates["ended_at"] = status, t.UTC()
			case status == entities.RouteActive && route.Status != entities.RouteDone:
				var others []uuid.UUID
				if err := tx.Model(&entities.CarrierRoute{}).Where("carrier_id = ? AND status = ? AND id <> ?", route.CarrierID, entities.RouteActive, route.ID).
					Pluck("id", &others).Error; err != nil {
					return err
				}
				if len(others) > 0 {
					if err := tx.Model(&entities.CarrierRoute{}).Where("id IN ?", others).
						Updates(map[string]any{"status": entities.RouteReplaced, "ended_at": t.UTC()}).Error; err != nil {
						return err
					}
					notify = append(notify, others...)
				}
				updates["status"], updates["ended_at"] = status, nil
			default:
				return failure{timetable.ErrInvalidStatus}
			}
		}
		if err := tx.Model(&entities.CarrierRoute{}).Where("id = ?", route.ID).Updates(updates).Error; err != nil {
			return err
		}
		if replan {
			p, err := timetable.LoadPredictor(tx, t)
			if err != nil {
				return err
			}
			return timetable.Replan(tx, route, stops, p)
		}
		return nil
	})
	if !ok {
		return
	}
	timetable.NotifyRoutes(c.Request.Context(), notify...)
	respond(c, http.StatusOK, id, user)
}

// DELETE /timetables/:id
func deleteTimetable(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	ok = editRoute(c, user, id, func(tx *gorm.DB, route *entities.CarrierRoute, _ []entities.CarrierRouteStop) error {
		for _, model := range []any{&entities.CarrierRouteStop{}, &entities.CarrierRouteNotice{}} {
			if err := tx.Where("route_id = ?", route.ID).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Where("id = ?", route.ID).Delete(&entities.CarrierRoute{}).Error
	})
	if !ok {
		return
	}
	timetable.NotifyRoutes(c.Request.Context(), id)
	c.Status(http.StatusNoContent)
}

type stopDto struct {
	Layover  *bool        `json:"layover"`
	DepartAt optionalTime `json:"departAt"`
	Note     *string      `json:"note"`
}

// PATCH /timetables/:id/stops/:position: make a stop a layover (or an ordinary stop again),
// set when the carrier goes on from it, and a note.
func updateStop(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	position, err := strconv.Atoi(c.Param("position"))
	if err != nil {
		errors.ReturnWithError(c, timetable.ErrInvalidStop)
		return
	}
	dto := stopDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	t := now()
	ok = editRoute(c, user, id, func(tx *gorm.DB, route *entities.CarrierRoute, stops []entities.CarrierRouteStop) error {
		if position < 1 || position >= len(stops)-1 {
			return failure{timetable.ErrInvalidStop}
		}
		if position < timetable.FirstEditable(stops) {
			return failure{timetable.ErrStopPassed}
		}
		stop := &stops[position]
		if dto.Layover != nil {
			stop.Layover = *dto.Layover
		}
		if dto.DepartAt.set {
			stop.DepartAt = dto.DepartAt.value
			if stop.DepartAt != nil {
				stop.Layover = true
			}
		}
		if dto.Note != nil {
			note := strings.TrimSpace(*dto.Note)
			if utf8.RuneCountInString(note) > timetable.MaxNoticeText {
				return failure{timetable.ErrInvalidNote}
			}
			stop.Note = note
		}
		if !stop.Layover {
			stop.DepartAt, stop.Note = nil, ""
		}
		if err := tx.Model(&entities.CarrierRouteStop{}).Where("route_id = ? AND position = ?", route.ID, position).
			Updates(map[string]any{"layover": stop.Layover, "depart_at": stop.DepartAt, "note": stop.Note}).Error; err != nil {
			return err
		}
		p, err := timetable.LoadPredictor(tx, t)
		if err != nil {
			return err
		}
		return timetable.Replan(tx, route, stops, p)
	})
	if !ok {
		return
	}
	timetable.NotifyRoutes(c.Request.Context(), id)
	respond(c, http.StatusOK, id, user)
}

type noticeDto struct {
	Code string `json:"code" binding:"required"`
	Text string `json:"text"`
	// The stop it starts at; the carrier's current stop when missing.
	Position *int `json:"position"`
}

// POST /timetables/:id/notices: the owner says why the carrier is late, or what goes on.
func addNotice(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	dto := noticeDto{}
	if err := c.ShouldBindJSON(&dto); err != nil {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if !slices.Contains(timetable.OwnerCodes, dto.Code) {
		errors.ReturnWithError(c, timetable.ErrInvalidNotice)
		return
	}
	text := strings.TrimSpace(dto.Text)
	if dto.Code == timetable.CodeOther && (text == "" || utf8.RuneCountInString(text) > timetable.MaxNoticeText) {
		errors.ReturnWithError(c, timetable.ErrInvalidNote)
		return
	}
	t := now()
	ok = editRoute(c, user, id, func(tx *gorm.DB, route *entities.CarrierRoute, stops []entities.CarrierRouteStop) error {
		position := timetable.Progress(stops)
		if dto.Position != nil {
			if *dto.Position < 0 || *dto.Position >= len(stops) {
				return failure{timetable.ErrInvalidStop}
			}
			position = *dto.Position
		}
		_, err := timetable.AddOwnerNotice(tx, route.ID, dto.Code, text, position, user.ID, t)
		return err
	})
	if !ok {
		return
	}
	timetable.NotifyRoutes(c.Request.Context(), id)
	respond(c, http.StatusCreated, id, user)
}

// DELETE /timetables/:id/notices/:noticeId: clear a notice, the owner's or an automatic one.
func clearNotice(c *gin.Context) {
	user, ok := signedIn(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	noticeID, ok := parseID(c, "noticeId")
	if !ok {
		return
	}
	t := now()
	ok = editRoute(c, user, id, func(tx *gorm.DB, route *entities.CarrierRoute, _ []entities.CarrierRouteStop) error {
		cleared, err := timetable.ClearNotice(tx, route.ID, noticeID, t)
		if err != nil {
			return err
		}
		if !cleared {
			return failure{timetable.ErrInvalidNotice}
		}
		return nil
	})
	if !ok {
		return
	}
	timetable.NotifyRoutes(c.Request.Context(), id)
	respond(c, http.StatusOK, id, user)
}

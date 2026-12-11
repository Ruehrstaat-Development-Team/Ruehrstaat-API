package logistics

import (
	goerrors "errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/commodity"
	"ruehrstaat-backend/services/galaxy"
	"ruehrstaat-backend/services/logistics"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type targetInput struct {
	Commodity string `json:"commodity" binding:"required,max=64"`
	// Tonnes needed; ignored for fill targets.
	Required int64 `json:"required" binding:"min=0,max=10000000"`
	Provided int64 `json:"provided" binding:"min=0,max=10000000"`
	// "As much as possible": the carriers' room decides.
	Fill bool `json:"fill"`
}

type windowInput struct {
	Start *time.Time `json:"start"`
	End   *time.Time `json:"end"`
}

type createOperationBody struct {
	// Empty means colonisation, as before there were types.
	Type          entities.OperationType `json:"type" binding:"max=24"`
	Name          string                 `json:"name" binding:"max=120"`
	System        string                 `json:"system" binding:"max=128"`
	Station       string                 `json:"station" binding:"max=128"`
	SourceSystem  string                 `json:"sourceSystem" binding:"max=128"`
	SourceStation string                 `json:"sourceStation" binding:"max=128"`
	Window        *windowInput           `json:"window"`
	Notes         string                 `json:"notes" binding:"max=4000"`
	// Colonisation: a construction site someone has docked at with the app; its requirements
	// are used.
	SiteMarketID string `json:"siteMarketId" binding:"max=20"`
	// Community goal: a goal a member's app reported; its station, system and end are used.
	GoalID  *int64        `json:"goalId" binding:"omitempty,min=1"`
	Targets []targetInput `json:"targets" binding:"max=200,dive"`
}

type updateOperationBody struct {
	Name          *string `json:"name"`
	System        *string `json:"system" binding:"omitempty,max=128"`
	Station       *string `json:"station" binding:"omitempty,max=128"`
	SourceSystem  *string `json:"sourceSystem" binding:"omitempty,max=128"`
	SourceStation *string `json:"sourceStation" binding:"omitempty,max=128"`
	// Replaces both times; a window with neither clears it.
	Window *windowInput              `json:"window"`
	Notes  *string                   `json:"notes" binding:"omitempty,max=4000"`
	Status *entities.OperationStatus `json:"status"`
	// "" unlinks the site.
	SiteMarketID *string `json:"siteMarketId" binding:"omitempty,max=20"`
	// 0 unlinks the community goal.
	GoalID  *int64         `json:"goalId" binding:"omitempty,min=0"`
	Targets *[]targetInput `json:"targets" binding:"omitempty,max=200,dive"`
}

type phaseBody struct {
	Phase entities.OperationPhase `json:"phase" binding:"required,max=16"`
}

type carrierBody struct {
	// A limit in tonnes on the space the carrier gives the operation, which otherwise follows
	// its free space in the game. Left out, a joined carrier keeps its limit.
	Space *int64 `json:"space" binding:"omitempty,min=0,max=100000"`
	// Drops the limit: the space follows the game again.
	FollowGame bool `json:"followGame"`
}

type operationSummary struct {
	ID           uuid.UUID                 `json:"id"`
	Type         entities.OperationType    `json:"type"`
	Name         string                    `json:"name"`
	System       string                    `json:"system"`
	Station      string                    `json:"station"`
	Phase        entities.OperationPhase   `json:"phase"`
	Phases       []entities.OperationPhase `json:"phases"`
	Status       entities.OperationStatus  `json:"status"`
	WindowStart  *time.Time                `json:"windowStart"`
	WindowEnd    *time.Time                `json:"windowEnd"`
	Site         *logistics.SiteView       `json:"site"`
	Totals       logistics.Totals          `json:"totals"`
	Commodities  int                       `json:"commodities"`
	Participants int                       `json:"participants"`
	Carriers     int                       `json:"carriers"`
	Joined       bool                      `json:"joined"`
	CreatedBy    *logistics.UserRef        `json:"createdBy"`
	UpdatedAt    time.Time                 `json:"updatedAt"`
}

type siteSummary struct {
	logistics.SiteView
	Commodities int                      `json:"commodities"`
	Required    int64                    `json:"required"`
	Provided    int64                    `json:"provided"`
	Operations  []logistics.OperationRef `json:"operations"`
}

func bindJSON(c *gin.Context, into any) bool {
	if err := c.ShouldBindJSON(into); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return false
	}
	return true
}

func cleanName(name string) (string, *errors.RstError) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 120 {
		return "", logistics.ErrInvalidName
	}
	return name, nil
}

// siteName is the site's own name without the game's "Orbital Construction Site: " prefix.
func siteName(site *entities.ConstructionSite) string {
	if _, name, ok := strings.Cut(site.Name, ": "); ok && name != "" {
		return name
	}
	return site.Name
}

func parseTargets(operation uuid.UUID, in []targetInput) ([]entities.OperationTarget, *errors.RstError) {
	out := make([]entities.OperationTarget, 0, len(in))
	seen := map[string]bool{}
	for _, t := range in {
		known, ok := commodity.Lookup(t.Commodity)
		if !ok {
			return nil, logistics.ErrUnknownCommodity
		}
		if seen[known.Symbol] {
			return nil, logistics.ErrDuplicateCommodity
		}
		seen[known.Symbol] = true
		target := entities.OperationTarget{OperationID: operation, Commodity: known.Symbol, Fill: t.Fill}
		if !t.Fill {
			if t.Required < 1 {
				return nil, logistics.ErrInvalidTarget
			}
			target.Required, target.Provided = t.Required, min(t.Provided, t.Required)
		}
		out = append(out, target)
	}
	return out, nil
}

func parseWindow(in *windowInput) (start, end *time.Time, err *errors.RstError) {
	if in == nil {
		return nil, nil, nil
	}
	if in.Start != nil {
		t := in.Start.UTC()
		start = &t
	}
	if in.End != nil {
		t := in.End.UTC()
		end = &t
	}
	if start != nil && end != nil && !end.After(*start) {
		return nil, nil, logistics.ErrInvalidWindow
	}
	return start, end, nil
}

// applyGoal points an operation at a community goal: its station and system unless typed in,
// and its end unless an end is set.
func applyGoal(op *entities.LogisticsOperation, goal *entities.CommunityGoal) {
	op.GoalID = &goal.ID
	if op.Station == "" && op.System == "" {
		op.Station, op.System = goal.Station, goal.System
		op.DestinationMarketID = nil
	}
	if op.WindowEnd == nil && goal.Expiry != nil {
		end := *goal.Expiry
		op.WindowEnd = &end
	}
}

func findSite(c *gin.Context, value string) (*entities.ConstructionSite, bool) {
	id, ok := parseMarketID(value)
	if !ok {
		errors.ReturnWithError(c, logistics.ErrSiteNotFound)
		return nil, false
	}
	site := &entities.ConstructionSite{}
	if err := db.DB.Where("market_id = ?", id).First(site).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, logistics.ErrSiteNotFound)
		} else {
			internal(c, err)
		}
		return nil, false
	}
	return site, true
}

// GET /logistics/operations?status=active|done|archived|all (default active). Active are the
// running ones; done ones stay out of the way until archived.
func listOperations(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	query := db.DB.Order("updated_at DESC")
	switch c.DefaultQuery("status", "active") {
	case "all":
	case "active":
		query = query.Where("status = ? AND phase <> ?", entities.OperationActive, entities.PhaseDone)
	case "done", "complete":
		query = query.Where("status = ? AND phase = ?", entities.OperationActive, entities.PhaseDone)
	case "archived":
		query = query.Where("status = ?", entities.OperationArchived)
	default:
		errors.ReturnWithError(c, logistics.ErrInvalidStatus)
		return
	}
	var operations []entities.LogisticsOperation
	if err := query.Find(&operations).Error; err != nil {
		internal(c, err)
		return
	}
	views, err := logistics.LoadMany(db.DB, operations, user)
	if err != nil {
		internal(c, err)
		return
	}
	out := make([]operationSummary, 0, len(views))
	for _, v := range views {
		out = append(out, operationSummary{
			ID: v.ID, Type: v.Type, Name: v.Name, System: v.System, Station: v.Station, Phase: v.Phase, Phases: v.Phases,
			Status: v.Status, WindowStart: v.WindowStart, WindowEnd: v.WindowEnd, Site: v.Site, Totals: v.Totals,
			Commodities: len(v.Targets), Participants: len(v.Participants), Carriers: len(v.Carriers),
			Joined: v.Joined, CreatedBy: v.CreatedBy, UpdatedAt: v.UpdatedAt,
		})
	}
	c.JSON(http.StatusOK, out)
}

// POST /logistics/operations: a colonisation operation from a construction site, or any
// operation with its commodities listed. The creator takes part right away.
func createOperation(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	body := createOperationBody{}
	if !bindJSON(c, &body) {
		return
	}
	if body.Type == "" {
		body.Type = entities.OperationColonisation
	}
	if !entities.IsValidOperationType(body.Type) {
		errors.ReturnWithError(c, logistics.ErrInvalidType)
		return
	}

	now := time.Now().UTC()
	op := entities.LogisticsOperation{
		ID: uuid.New(), Type: body.Type, Status: entities.OperationActive, CreatedByID: user.ID,
		System: strings.TrimSpace(body.System), Station: strings.TrimSpace(body.Station),
		SourceSystem: strings.TrimSpace(body.SourceSystem), SourceStation: strings.TrimSpace(body.SourceStation),
		Notes: strings.TrimSpace(body.Notes), Phase: body.Type.FirstPhase(),
	}
	op.History = entities.PhaseChanges{{Phase: op.Phase, At: now, ByID: &user.ID}}
	var err *errors.RstError
	if op.WindowStart, op.WindowEnd, err = parseWindow(body.Window); err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	name := body.Name
	if body.SiteMarketID != "" && body.Type == entities.OperationColonisation {
		site, ok := findSite(c, body.SiteMarketID)
		if !ok {
			return
		}
		op.SiteMarketID = &site.MarketID
		if strings.TrimSpace(name) == "" {
			name = siteName(site)
		}
		if op.System == "" {
			op.System = site.System
		}
		if op.Station == "" {
			op.Station = site.Name
		}
	}
	if body.GoalID != nil {
		if body.Type != entities.OperationCommunityGoal {
			errors.ReturnWithError(c, logistics.ErrNotGoalOperation)
			return
		}
		goal, failure, dbErr := findGoal(db.DB, *body.GoalID)
		if dbErr != nil {
			internal(c, dbErr)
			return
		}
		if failure != nil {
			errors.ReturnWithError(c, failure)
			return
		}
		applyGoal(&op, goal)
		if strings.TrimSpace(name) == "" {
			name = goal.Title
		}
	}
	if op.Name, err = cleanName(name); err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	targets, err := parseTargets(op.ID, body.Targets)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	if op.SiteMarketID == nil && len(targets) == 0 {
		errors.ReturnWithError(c, logistics.ErrNoTargets)
		return
	}

	if txErr := db.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		if len(targets) > 0 {
			if err := tx.Create(&targets).Error; err != nil {
				return err
			}
		}
		return tx.Create(&entities.OperationParticipant{OperationID: op.ID, UserID: user.ID, JoinedAt: now}).Error
	}); txErr != nil {
		internal(c, txErr)
		return
	}
	respondOperation(c, http.StatusCreated, op.ID, user)
}

// GET /logistics/operations/:id
func getOperation(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	respondOK(c, id, user)
}

// PATCH /logistics/operations/:id: the creator or staff. The type stays as created.
func updateOperation(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := updateOperationBody{}
	if !bindJSON(c, &body) {
		return
	}

	var site *entities.ConstructionSite
	if body.SiteMarketID != nil && *body.SiteMarketID != "" {
		if site, ok = findSite(c, *body.SiteMarketID); !ok {
			return
		}
	}

	var failure *errors.RstError
	txErr := db.DB.Transaction(func(tx *gorm.DB) error {
		op := &entities.LogisticsOperation{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(op).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				failure = logistics.ErrOperationNotFound
				return nil
			}
			return err
		}
		if !logistics.CanEditOperation(user, op) {
			failure = logistics.ErrNotLead
			return nil
		}
		if body.Name != nil {
			name, err := cleanName(*body.Name)
			if err != nil {
				failure = err
				return nil
			}
			op.Name = name
		}
		station, system := op.Station, op.System
		for _, field := range []struct{ to, from *string }{
			{&op.System, body.System}, {&op.Station, body.Station}, {&op.SourceSystem, body.SourceSystem},
			{&op.SourceStation, body.SourceStation}, {&op.Notes, body.Notes},
		} {
			if field.from != nil {
				*field.to = strings.TrimSpace(*field.from)
			}
		}
		// Another destination: its market is learnt again from the next sale there.
		if !galaxy.SameName(station, op.Station) || !galaxy.SameName(system, op.System) {
			op.DestinationMarketID = nil
		}
		if body.Window != nil {
			start, end, err := parseWindow(body.Window)
			if err != nil {
				failure = err
				return nil
			}
			op.WindowStart, op.WindowEnd = start, end
		}
		if body.Status != nil {
			if !entities.IsValidOperationStatus(*body.Status) {
				failure = logistics.ErrInvalidStatus
				return nil
			}
			op.Status = *body.Status
		}
		if body.SiteMarketID != nil && op.Type == entities.OperationColonisation {
			op.SiteMarketID = nil
			if site != nil {
				op.SiteMarketID = &site.MarketID
			}
		}
		if body.GoalID != nil {
			if *body.GoalID == 0 {
				op.GoalID = nil
			} else if op.Type != entities.OperationCommunityGoal {
				failure = logistics.ErrNotGoalOperation
				return nil
			} else {
				goal, notFound, err := findGoal(tx, *body.GoalID)
				if err != nil {
					return err
				}
				if notFound != nil {
					failure = notFound
					return nil
				}
				if op.GoalID == nil || *op.GoalID != goal.ID {
					applyGoal(op, goal)
				}
			}
		}
		if body.Targets != nil {
			targets, err := parseTargets(op.ID, *body.Targets)
			if err != nil {
				failure = err
				return nil
			}
			// What was loaded stays known for the commodities that stay fill targets.
			var before []entities.OperationTarget
			if err := tx.Where("operation_id = ?", op.ID).Find(&before).Error; err != nil {
				return err
			}
			for i := range targets {
				for _, old := range before {
					if old.Commodity == targets[i].Commodity && old.Fill && targets[i].Fill {
						targets[i].Loaded = old.Loaded
					}
				}
			}
			if err := tx.Where("operation_id = ?", op.ID).Delete(&entities.OperationTarget{}).Error; err != nil {
				return err
			}
			if len(targets) > 0 {
				if err := tx.Create(&targets).Error; err != nil {
					return err
				}
			}
		}
		return tx.Model(op).Select("Name", "System", "Station", "SourceSystem", "SourceStation", "DestinationMarketID", "GoalID", "WindowStart", "WindowEnd", "Notes", "Status", "SiteMarketID", "UpdatedAt").Updates(op).Error
	})
	if txErr != nil {
		internal(c, txErr)
		return
	}
	if failure != nil {
		errors.ReturnWithError(c, failure)
		return
	}
	logistics.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

// PUT /logistics/operations/:id/phase: the creator, staff or an owner of one of its carriers
// moves the operation on (or back). Leaving the loading phases fixes targets of "as much as
// possible" at what was loaded; going back to loading frees them again.
func movePhase(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := phaseBody{}
	if !bindJSON(c, &body) {
		return
	}

	var failure *errors.RstError
	changed := false
	txErr := db.DB.Transaction(func(tx *gorm.DB) error {
		op := &entities.LogisticsOperation{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(op).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				failure = logistics.ErrOperationNotFound
				return nil
			}
			return err
		}
		var owners []uuid.UUID
		if err := tx.Model(&entities.Carrier{}).
			Joins("JOIN logistics_operation_carriers oc ON oc.carrier_id = carriers.id AND oc.operation_id = ?", op.ID).
			Where("carriers.owner_id IS NOT NULL").Pluck("carriers.owner_id", &owners).Error; err != nil {
			return err
		}
		if !logistics.CanMovePhase(user, op, owners) {
			failure = logistics.ErrCannotMovePhase
			return nil
		}
		valid := false
		for _, phase := range op.Type.Phases() {
			valid = valid || phase == body.Phase
		}
		if !valid {
			failure = logistics.ErrInvalidPhase
			return nil
		}
		if op.Phase == body.Phase {
			return nil
		}

		switch {
		case op.Phase.Loads() && !body.Phase.Loads():
			// Fix the fill targets at what is loaded now.
			view, err := logistics.Load(tx, op, user)
			if err != nil {
				return err
			}
			for _, t := range view.Targets {
				if !t.Fill {
					continue
				}
				loaded := t.Delivered + t.OnCarriers + t.InShips
				if err := tx.Model(&entities.OperationTarget{}).Where("operation_id = ? AND commodity = ?", op.ID, t.Commodity).Update("loaded", loaded).Error; err != nil {
					return err
				}
			}
		case !op.Phase.Loads() && body.Phase.Loads():
			if err := tx.Model(&entities.OperationTarget{}).Where("operation_id = ?", op.ID).Update("loaded", nil).Error; err != nil {
				return err
			}
		}

		op.Phase = body.Phase
		op.History = append(op.History, entities.PhaseChange{Phase: body.Phase, At: time.Now().UTC(), ByID: &user.ID})
		changed = true
		return tx.Model(op).Select("Phase", "History", "UpdatedAt").Updates(op).Error
	})
	if txErr != nil {
		internal(c, txErr)
		return
	}
	if failure != nil {
		errors.ReturnWithError(c, failure)
		return
	}
	if changed {
		logistics.Notify(c.Request.Context(), id)
	}
	respondOK(c, id, user)
}

// DELETE /logistics/operations/:id: the creator or staff.
func deleteOperation(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	op, ok := findOperation(c, db.DB, id)
	if !ok {
		return
	}
	if !logistics.CanEditOperation(user, op) {
		errors.ReturnWithError(c, logistics.ErrNotLead)
		return
	}
	if err := db.DB.Transaction(func(tx *gorm.DB) error {
		for _, model := range []any{&entities.OperationTarget{}, &entities.OperationParticipant{}, &entities.OperationCarrier{}, &entities.LogisticsSale{}} {
			if err := tx.Where("operation_id = ?", id).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Delete(op).Error
	}); err != nil {
		internal(c, err)
		return
	}
	logistics.Notify(c.Request.Context(), id)
	c.Status(http.StatusNoContent)
}

// PUT /logistics/operations/:id/participants/me: the commander's ship cargo counts from now.
func joinOperation(c *gin.Context) {
	changeParticipation(c, true)
}

// DELETE /logistics/operations/:id/participants/me
func leaveOperation(c *gin.Context) {
	changeParticipation(c, false)
}

func changeParticipation(c *gin.Context, join bool) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	if _, ok := findOperation(c, db.DB, id); !ok {
		return
	}
	var err error
	if join {
		err = db.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&entities.OperationParticipant{OperationID: id, UserID: user.ID, JoinedAt: time.Now()}).Error
	} else {
		err = db.DB.Where("operation_id = ? AND user_id = ?", id, user.ID).Delete(&entities.OperationParticipant{}).Error
	}
	if err != nil {
		internal(c, err)
		return
	}
	logistics.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

// PUT /logistics/operations/:id/carriers/:carrierId {space?}: the carrier's owner (or an
// admin) lets its counted cargo count for the operation, or changes the space it gives it.
func addCarrier(c *gin.Context) {
	changeCarrier(c, true)
}

// DELETE /logistics/operations/:id/carriers/:carrierId: its owner, an admin, or the
// operation's creator.
func removeCarrier(c *gin.Context) {
	changeCarrier(c, false)
}

func changeCarrier(c *gin.Context, add bool) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	carrierID, ok := parseID(c, "carrierId")
	if !ok {
		return
	}
	body := carrierBody{}
	if add {
		// The body is optional.
		if err := c.ShouldBindJSON(&body); err != nil && !goerrors.Is(err, io.EOF) {
			c.Error(err)
			errors.ReturnWithError(c, dtoerr.InvalidDTO)
			return
		}
	}
	op, ok := findOperation(c, db.DB, id)
	if !ok {
		return
	}
	cr := &entities.Carrier{}
	if err := db.DB.Where("id = ?", carrierID).First(cr).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, logistics.ErrCarrierNotFound)
		} else {
			internal(c, err)
		}
		return
	}
	allowed := logistics.CanManageCarrier(user, cr) || (!add && logistics.CanEditOperation(user, op))
	if !allowed {
		errors.ReturnWithError(c, logistics.ErrNotCarrierOwner)
		return
	}

	err := db.DB.Transaction(func(tx *gorm.DB) error {
		if !add {
			return tx.Where("operation_id = ? AND carrier_id = ?", id, carrierID).Delete(&entities.OperationCarrier{}).Error
		}
		var joined int64
		if err := tx.Model(&entities.OperationCarrier{}).Where("operation_id = ? AND carrier_id = ?", id, carrierID).Count(&joined).Error; err != nil {
			return err
		}
		space := body.Space
		if body.FollowGame {
			space = nil
		}
		if joined > 0 {
			if body.Space == nil && !body.FollowGame {
				return nil
			}
			return tx.Model(&entities.OperationCarrier{}).Where("operation_id = ? AND carrier_id = ?", id, carrierID).Update("space", space).Error
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entities.OperationCarrier{
			OperationID: id, CarrierID: carrierID, AddedByID: user.ID, AddedAt: time.Now(), Space: space,
		}).Error
	})
	if err != nil {
		internal(c, err)
		return
	}
	logistics.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

type routeBody struct {
	// One of the carrier's timetables; null unlinks it.
	RouteID *uuid.UUID `json:"routeId"`
}

// PUT /logistics/operations/:id/carriers/:carrierId/route {routeId}: the carrier's owner, an
// admin or the operation's creator links one of the carrier's timetables, which the operation
// shows while it is underway, or with null unlinks it.
func linkRoute(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	carrierID, ok := parseID(c, "carrierId")
	if !ok {
		return
	}
	body := routeBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	op, ok := findOperation(c, db.DB, id)
	if !ok {
		return
	}
	cr := &entities.Carrier{}
	if err := db.DB.Where("id = ?", carrierID).First(cr).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, logistics.ErrCarrierNotFound)
		} else {
			internal(c, err)
		}
		return
	}
	if !logistics.CanLinkRoute(user, cr, op) {
		errors.ReturnWithError(c, logistics.ErrCannotLinkRoute)
		return
	}
	if body.RouteID != nil {
		route := &entities.CarrierRoute{}
		if err := db.DB.Where("id = ?", *body.RouteID).First(route).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				errors.ReturnWithError(c, logistics.ErrRouteNotFound)
			} else {
				internal(c, err)
			}
			return
		}
		if route.CarrierID != carrierID {
			errors.ReturnWithError(c, logistics.ErrOtherCarriersRoute)
			return
		}
	}

	result := db.DB.Model(&entities.OperationCarrier{}).Where("operation_id = ? AND carrier_id = ?", id, carrierID).Update("route_id", body.RouteID)
	if result.Error != nil {
		internal(c, result.Error)
		return
	}
	if result.RowsAffected == 0 {
		errors.ReturnWithError(c, logistics.ErrCarrierNotJoined)
		return
	}
	logistics.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

// GET /logistics/sites: construction sites commanders docked at with the app in the last 90
// days, newest first, with the operations building them.
func listSites(c *gin.Context) {
	if _, ok := member(c); !ok {
		return
	}
	var sites []entities.ConstructionSite
	if err := db.DB.Where("seen_at > ?", time.Now().AddDate(0, 0, -90)).Order("seen_at DESC").Limit(50).Find(&sites).Error; err != nil {
		internal(c, err)
		return
	}
	ids := make([]int64, 0, len(sites))
	for _, s := range sites {
		ids = append(ids, s.MarketID)
	}
	var operations []entities.LogisticsOperation
	if len(ids) > 0 {
		if err := db.DB.Select("id", "name", "site_market_id").Where("site_market_id IN ? AND status <> ?", ids, entities.OperationArchived).Find(&operations).Error; err != nil {
			internal(c, err)
			return
		}
	}
	out := make([]siteSummary, 0, len(sites))
	for _, s := range sites {
		summary := siteSummary{
			SiteView: logistics.SiteView{
				MarketID: formatMarketID(s.MarketID), Name: s.Name, System: s.System, StationType: s.StationType,
				Progress: s.Progress, Complete: s.Complete, Failed: s.Failed, SeenAt: s.SeenAt,
			},
			Commodities: len(s.Resources), Operations: []logistics.OperationRef{},
		}
		for _, r := range s.Resources {
			summary.Required += r.Required
			summary.Provided += r.Provided
		}
		for _, op := range operations {
			if op.SiteMarketID != nil && *op.SiteMarketID == s.MarketID {
				summary.Operations = append(summary.Operations, logistics.OperationRef{ID: op.ID, Name: op.Name})
			}
		}
		out = append(out, summary)
	}
	c.JSON(http.StatusOK, out)
}

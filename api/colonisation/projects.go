package colonisation

import (
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/colonisation"
	"ruehrstaat-backend/services/commodity"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type resourceInput struct {
	Commodity string `json:"commodity" binding:"required,max=64"`
	Required  int64  `json:"required" binding:"min=1,max=10000000"`
	Provided  int64  `json:"provided" binding:"min=0,max=10000000"`
}

type createProjectBody struct {
	Name   string `json:"name" binding:"max=120"`
	System string `json:"system" binding:"max=128"`
	// A construction site someone has docked at with the app; its requirements are used.
	SiteMarketID string          `json:"siteMarketId" binding:"max=20"`
	Resources    []resourceInput `json:"resources" binding:"max=200,dive"`
}

type updateProjectBody struct {
	Name   *string                             `json:"name"`
	System *string                             `json:"system" binding:"omitempty,max=128"`
	Status *entities.ColonisationProjectStatus `json:"status"`
	// "" unlinks the site.
	SiteMarketID *string          `json:"siteMarketId" binding:"omitempty,max=20"`
	Resources    *[]resourceInput `json:"resources" binding:"omitempty,max=200,dive"`
}

type projectSummary struct {
	ID           uuid.UUID                          `json:"id"`
	Name         string                             `json:"name"`
	System       string                             `json:"system"`
	Status       entities.ColonisationProjectStatus `json:"status"`
	Site         *colonisation.SiteView             `json:"site"`
	Totals       colonisation.Totals                `json:"totals"`
	Commodities  int                                `json:"commodities"`
	Participants int                                `json:"participants"`
	Carriers     int                                `json:"carriers"`
	Joined       bool                               `json:"joined"`
	CreatedBy    *colonisation.UserRef              `json:"createdBy"`
	UpdatedAt    time.Time                          `json:"updatedAt"`
}

type siteSummary struct {
	colonisation.SiteView
	Commodities int                       `json:"commodities"`
	Required    int64                     `json:"required"`
	Provided    int64                     `json:"provided"`
	Projects    []colonisation.ProjectRef `json:"projects"`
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
		return "", colonisation.ErrInvalidName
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

func parseResources(project uuid.UUID, in []resourceInput) ([]entities.ColonisationProjectResource, *errors.RstError) {
	out := make([]entities.ColonisationProjectResource, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		known, ok := commodity.Lookup(r.Commodity)
		if !ok {
			return nil, colonisation.ErrUnknownCommodity
		}
		if seen[known.Symbol] {
			return nil, colonisation.ErrDuplicateCommodity
		}
		seen[known.Symbol] = true
		out = append(out, entities.ColonisationProjectResource{ProjectID: project, Commodity: known.Symbol, Required: r.Required, Provided: min(r.Provided, r.Required)})
	}
	return out, nil
}

func findSite(c *gin.Context, value string) (*entities.ConstructionSite, bool) {
	id, ok := parseMarketID(value)
	if !ok {
		errors.ReturnWithError(c, colonisation.ErrSiteNotFound)
		return nil, false
	}
	site := &entities.ConstructionSite{}
	if err := db.DB.Where("market_id = ?", id).First(site).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, colonisation.ErrSiteNotFound)
		} else {
			internal(c, err)
		}
		return nil, false
	}
	return site, true
}

// GET /colonisation/projects?status=active|complete|archived|all (default active).
func listProjects(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	query := db.DB.Order("updated_at DESC")
	switch status := entities.ColonisationProjectStatus(c.DefaultQuery("status", string(entities.ColonisationProjectActive))); {
	case status == "all":
	case entities.IsValidColonisationProjectStatus(status):
		query = query.Where("status = ?", status)
	default:
		errors.ReturnWithError(c, colonisation.ErrInvalidStatus)
		return
	}
	var projects []entities.ColonisationProject
	if err := query.Find(&projects).Error; err != nil {
		internal(c, err)
		return
	}
	views, err := colonisation.LoadMany(db.DB, projects, user)
	if err != nil {
		internal(c, err)
		return
	}
	out := make([]projectSummary, 0, len(views))
	for _, v := range views {
		out = append(out, projectSummary{
			ID: v.ID, Name: v.Name, System: v.System, Status: v.Status, Site: v.Site, Totals: v.Totals,
			Commodities: len(v.Resources), Participants: len(v.Participants), Carriers: len(v.Carriers),
			Joined: v.Joined, CreatedBy: v.CreatedBy, UpdatedAt: v.UpdatedAt,
		})
	}
	c.JSON(http.StatusOK, out)
}

// POST /colonisation/projects: from a construction site, or with the requirements by hand.
// The creator takes part right away.
func createProject(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	body := createProjectBody{}
	if !bindJSON(c, &body) {
		return
	}

	project := entities.ColonisationProject{ID: uuid.New(), Status: entities.ColonisationProjectActive, CreatedByID: user.ID, System: strings.TrimSpace(body.System)}
	name := body.Name
	if body.SiteMarketID != "" {
		site, ok := findSite(c, body.SiteMarketID)
		if !ok {
			return
		}
		project.SiteMarketID = &site.MarketID
		if strings.TrimSpace(name) == "" {
			name = siteName(site)
		}
		if project.System == "" {
			project.System = site.System
		}
	}
	var err *errors.RstError
	if project.Name, err = cleanName(name); err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	resources, err := parseResources(project.ID, body.Resources)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	if project.SiteMarketID == nil && len(resources) == 0 {
		errors.ReturnWithError(c, colonisation.ErrNoRequirements)
		return
	}

	now := time.Now()
	if txErr := db.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&project).Error; err != nil {
			return err
		}
		if len(resources) > 0 {
			if err := tx.Create(&resources).Error; err != nil {
				return err
			}
		}
		return tx.Create(&entities.ColonisationParticipant{ProjectID: project.ID, UserID: user.ID, JoinedAt: now}).Error
	}); txErr != nil {
		internal(c, txErr)
		return
	}
	respondProject(c, http.StatusCreated, project.ID, user)
}

// GET /colonisation/projects/:id
func getProject(c *gin.Context) {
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

// PATCH /colonisation/projects/:id: the creator or staff.
func updateProject(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := updateProjectBody{}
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
		project := &entities.ColonisationProject{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(project).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				failure = colonisation.ErrProjectNotFound
				return nil
			}
			return err
		}
		if !colonisation.CanEditProject(user, project) {
			failure = colonisation.ErrNotProjectLead
			return nil
		}
		if body.Name != nil {
			name, err := cleanName(*body.Name)
			if err != nil {
				failure = err
				return nil
			}
			project.Name = name
		}
		if body.System != nil {
			project.System = strings.TrimSpace(*body.System)
		}
		if body.Status != nil {
			if !entities.IsValidColonisationProjectStatus(*body.Status) {
				failure = colonisation.ErrInvalidStatus
				return nil
			}
			project.Status = *body.Status
		}
		if body.SiteMarketID != nil {
			project.SiteMarketID = nil
			if site != nil {
				project.SiteMarketID = &site.MarketID
			}
		}
		if body.Resources != nil {
			resources, err := parseResources(project.ID, *body.Resources)
			if err != nil {
				failure = err
				return nil
			}
			if err := tx.Where("project_id = ?", project.ID).Delete(&entities.ColonisationProjectResource{}).Error; err != nil {
				return err
			}
			if len(resources) > 0 {
				if err := tx.Create(&resources).Error; err != nil {
					return err
				}
			}
		}
		return tx.Model(project).Select("Name", "System", "Status", "SiteMarketID", "UpdatedAt").Updates(project).Error
	})
	if txErr != nil {
		internal(c, txErr)
		return
	}
	if failure != nil {
		errors.ReturnWithError(c, failure)
		return
	}
	colonisation.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

// DELETE /colonisation/projects/:id: the creator or staff.
func deleteProject(c *gin.Context) {
	user, ok := member(c)
	if !ok {
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	project, ok := findProject(c, db.DB, id)
	if !ok {
		return
	}
	if !colonisation.CanEditProject(user, project) {
		errors.ReturnWithError(c, colonisation.ErrNotProjectLead)
		return
	}
	if err := db.DB.Transaction(func(tx *gorm.DB) error {
		for _, model := range []any{&entities.ColonisationProjectResource{}, &entities.ColonisationParticipant{}, &entities.ColonisationProjectCarrier{}} {
			if err := tx.Where("project_id = ?", id).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Delete(project).Error
	}); err != nil {
		internal(c, err)
		return
	}
	colonisation.Notify(c.Request.Context(), id)
	c.Status(http.StatusNoContent)
}

// PUT /colonisation/projects/:id/participants/me: the commander's ship cargo counts from now.
func joinProject(c *gin.Context) {
	changeParticipation(c, true)
}

// DELETE /colonisation/projects/:id/participants/me
func leaveProject(c *gin.Context) {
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
	if _, ok := findProject(c, db.DB, id); !ok {
		return
	}
	var err error
	if join {
		err = db.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&entities.ColonisationParticipant{ProjectID: id, UserID: user.ID, JoinedAt: time.Now()}).Error
	} else {
		err = db.DB.Where("project_id = ? AND user_id = ?", id, user.ID).Delete(&entities.ColonisationParticipant{}).Error
	}
	if err != nil {
		internal(c, err)
		return
	}
	colonisation.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

// PUT /colonisation/projects/:id/carriers/:carrierId: the carrier's owner (or an admin) lets
// its counted cargo count for the project.
func addCarrier(c *gin.Context) {
	changeCarrier(c, true)
}

// DELETE /colonisation/projects/:id/carriers/:carrierId: its owner, an admin, or the
// project's creator.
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
	project, ok := findProject(c, db.DB, id)
	if !ok {
		return
	}
	cr := &entities.Carrier{}
	if err := db.DB.Where("id = ?", carrierID).First(cr).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, colonisation.ErrCarrierNotFound)
		} else {
			internal(c, err)
		}
		return
	}
	allowed := colonisation.CanManageCarrier(user, cr) || (!add && colonisation.CanEditProject(user, project))
	if !allowed {
		errors.ReturnWithError(c, colonisation.ErrNotCarrierOwner)
		return
	}
	var err error
	if add {
		err = db.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&entities.ColonisationProjectCarrier{ProjectID: id, CarrierID: carrierID, AddedByID: user.ID, AddedAt: time.Now()}).Error
	} else {
		err = db.DB.Where("project_id = ? AND carrier_id = ?", id, carrierID).Delete(&entities.ColonisationProjectCarrier{}).Error
	}
	if err != nil {
		internal(c, err)
		return
	}
	colonisation.Notify(c.Request.Context(), id)
	respondOK(c, id, user)
}

// GET /colonisation/sites: construction sites commanders docked at with the app in the last
// 90 days, newest first, with the projects building them.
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
	var projects []entities.ColonisationProject
	if len(ids) > 0 {
		if err := db.DB.Select("id", "name", "site_market_id").Where("site_market_id IN ? AND status <> ?", ids, entities.ColonisationProjectArchived).Find(&projects).Error; err != nil {
			internal(c, err)
			return
		}
	}
	out := make([]siteSummary, 0, len(sites))
	for _, s := range sites {
		summary := siteSummary{
			SiteView: colonisation.SiteView{
				MarketID: formatMarketID(s.MarketID), Name: s.Name, System: s.System, StationType: s.StationType,
				Progress: s.Progress, Complete: s.Complete, Failed: s.Failed, SeenAt: s.SeenAt,
			},
			Commodities: len(s.Resources), Projects: []colonisation.ProjectRef{},
		}
		for _, r := range s.Resources {
			summary.Required += r.Required
			summary.Provided += r.Provided
		}
		for _, p := range projects {
			if p.SiteMarketID != nil && *p.SiteMarketID == s.MarketID {
				summary.Projects = append(summary.Projects, colonisation.ProjectRef{ID: p.ID, Name: p.Name})
			}
		}
		out = append(out, summary)
	}
	c.JSON(http.StatusOK, out)
}

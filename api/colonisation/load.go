package colonisation

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/colonisation"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// member signs in the website user and checks they may see colonisation projects.
func member(c *gin.Context) (*entities.User, bool) {
	user, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return nil, false
	}
	if !colonisation.CanTakePart(user) {
		errors.ReturnWithError(c, colonisation.ErrMembersOnly)
		return nil, false
	}
	return user, true
}

func parseID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		errors.ReturnWithError(c, colonisation.ErrInvalidID)
		return uuid.Nil, false
	}
	return id, true
}

func parseMarketID(value string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	return id, err == nil && id > 0
}

func formatMarketID(id int64) string {
	return strconv.FormatInt(id, 10)
}

func internal(c *gin.Context, err error) {
	c.Error(err)
	errors.ReturnWithError(c, colonisation.ErrInternal)
}

// findProject loads a project or answers 404.
func findProject(c *gin.Context, tx *gorm.DB, id uuid.UUID) (*entities.ColonisationProject, bool) {
	project := &entities.ColonisationProject{}
	if err := tx.Where("id = ?", id).First(project).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, colonisation.ErrProjectNotFound)
		} else {
			internal(c, err)
		}
		return nil, false
	}
	return project, true
}

// respondProject answers with the project's page as the viewer sees it.
func respondProject(c *gin.Context, status int, id uuid.UUID, viewer *entities.User) {
	project, ok := findProject(c, db.DB, id)
	if !ok {
		return
	}
	view, err := colonisation.Load(db.DB, project, viewer)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(status, view)
}

func respondOK(c *gin.Context, id uuid.UUID, viewer *entities.User) {
	respondProject(c, http.StatusOK, id, viewer)
}

// journalTime limits a time the desktop app reports to at most a few minutes past now; a
// missing time means now.
func journalTime(at *time.Time, now time.Time) time.Time {
	if at == nil || at.After(now.Add(maxClockSkew)) {
		return now.UTC()
	}
	return at.UTC()
}

const maxClockSkew = 5 * time.Minute

// Outcomes of a journal upload, as the carrier connector reports them.
const (
	outcomeChanged   = "changed"
	outcomeUnchanged = "unchanged"
	outcomeOutdated  = "outdated"
)

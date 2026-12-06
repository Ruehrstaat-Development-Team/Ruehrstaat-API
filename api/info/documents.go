package info

import (
	"net/http"
	"strconv"
	"strings"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/info"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	defaultListLimit = 200
	maxListLimit     = 500
)

func publicListDocuments(c *gin.Context) { listDocuments(c, nil) }

func viewerListDocuments(c *gin.Context) {
	viewer, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	listDocuments(c, viewer)
}

// listDocuments lists the documents the viewer may read, by title. `q` searches titles, summaries and
// the text of the documents (`titleOnly=true`: titles only, for the link autocomplete).
func listDocuments(c *gin.Context, viewer *entities.User) {
	limit := defaultListLimit
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			errors.ReturnWithError(c, dtoerr.InvalidDTO)
			return
		}
		limit = min(parsed, maxListLimit)
	}

	query := db.DB.WithContext(c.Request.Context()).Model(&entities.InfoDocument{}).
		Where("visibility IN ?", entities.ReadableInfoVisibilities(viewer))
	if category := entities.InfoCategory(c.Query("category")); category != "" {
		if !entities.IsValidInfoCategory(category) {
			errors.ReturnWithError(c, info.ErrInvalidCategory)
			return
		}
		query = query.Where("category = ?", category)
	}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		pattern := "%" + escapeLike(q) + "%"
		if c.Query("titleOnly") == "true" {
			query = query.Where("title ILIKE ?", pattern)
		} else {
			query = query.Where("title ILIKE ? OR summary ILIKE ? OR EXISTS (SELECT 1 FROM info_blocks b WHERE b.document_id = info_documents.id AND (b.plain_text ILIKE ? OR b.heading ILIKE ?))",
				pattern, pattern, pattern, pattern)
		}
	}

	docs := []entities.InfoDocument{}
	if err := query.Order("title ASC").Limit(limit).Find(&docs).Error; err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	out := make([]documentSummary, len(docs))
	for i := range docs {
		out[i] = summarize(&docs[i])
	}
	c.JSON(http.StatusOK, out)
}

func publicGetDocument(c *gin.Context) { getDocument(c, nil) }

func viewerGetDocument(c *gin.Context) {
	viewer, err := auth.RequireSessionBoundAuth(c)
	if err != nil {
		errors.ReturnWithError(c, err)
		return
	}
	getDocument(c, viewer)
}

func getDocument(c *gin.Context, viewer *entities.User) {
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	tx := db.DB.WithContext(c.Request.Context())
	doc, rstErr := findReadableDocument(c, tx, id, viewer)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	resp, err := buildDocumentResponse(tx, doc, viewer)
	if err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	c.JSON(http.StatusOK, resp)
}

func createDocument(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	body := createDocumentBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	for _, check := range []*errors.RstError{validateTitle(body.Title), validateSummary(body.Summary)} {
		if check != nil {
			errors.ReturnWithError(c, check)
			return
		}
	}
	if !entities.IsValidInfoCategory(body.Category) {
		errors.ReturnWithError(c, info.ErrInvalidCategory)
		return
	}
	if !entities.IsValidInfoVisibility(body.Visibility) {
		errors.ReturnWithError(c, info.ErrInvalidVisibility)
		return
	}

	doc := &entities.InfoDocument{
		Title:       strings.TrimSpace(body.Title),
		Summary:     strings.TrimSpace(body.Summary),
		Category:    body.Category,
		Visibility:  body.Visibility,
		CreatedByID: user.ID,
		UpdatedByID: user.ID,
	}
	tx := db.DB.WithContext(c.Request.Context())
	if err := tx.Create(doc).Error; err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	resp, err := buildDocumentResponse(tx, doc, user)
	if err != nil {
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	c.JSON(http.StatusCreated, resp)
}

func updateDocument(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := updateDocumentBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if body.Title != nil {
		if err := validateTitle(*body.Title); err != nil {
			errors.ReturnWithError(c, err)
			return
		}
	}
	if body.Summary != nil {
		if err := validateSummary(*body.Summary); err != nil {
			errors.ReturnWithError(c, err)
			return
		}
	}
	if body.Category != nil && !entities.IsValidInfoCategory(*body.Category) {
		errors.ReturnWithError(c, info.ErrInvalidCategory)
		return
	}
	if body.Visibility != nil && !entities.IsValidInfoVisibility(*body.Visibility) {
		errors.ReturnWithError(c, info.ErrInvalidVisibility)
		return
	}

	var resp *documentResponse
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		doc, err := lockDocument(c, tx, id)
		if err != nil {
			return err
		}
		if body.Title != nil {
			doc.Title = strings.TrimSpace(*body.Title)
		}
		if body.Summary != nil {
			doc.Summary = strings.TrimSpace(*body.Summary)
		}
		if body.Category != nil {
			doc.Category = *body.Category
		}
		if body.Visibility != nil {
			doc.Visibility = *body.Visibility
		}
		doc.UpdatedByID = user.ID
		if err := tx.Model(doc).Select("Title", "Summary", "Category", "Visibility", "UpdatedByID", "UpdatedAt").Updates(doc).Error; err != nil {
			return internal(c, err)
		}
		built, buildErr := buildDocumentResponse(tx, doc, user)
		if buildErr != nil {
			return internal(c, buildErr)
		}
		resp = built
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// deleteDocument removes a document with all its blocks and images. Admins only, with a fresh session.
func deleteDocument(c *gin.Context) {
	if _, _, authErr := auth.RequireFreshAdminSession(c); authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	id, ok := parseID(c, "id")
	if !ok {
		return
	}

	mediaIDs := []uuid.UUID{}
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		doc, err := lockDocument(c, tx, id)
		if err != nil {
			return err
		}
		if err := tx.Model(&entities.InfoBlock{}).Where("document_id = ? AND media_id IS NOT NULL", doc.ID).Pluck("media_id", &mediaIDs).Error; err != nil {
			return internal(c, err)
		}
		// Blocks and links go with the document (ON DELETE CASCADE).
		if err := tx.Delete(doc).Error; err != nil {
			return internal(c, err)
		}
		if len(mediaIDs) > 0 {
			if err := tx.Where("id IN ?", mediaIDs).Delete(&entities.MediaAsset{}).Error; err != nil {
				return internal(c, err)
			}
		}
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	for _, mediaID := range mediaIDs {
		media.Remove(mediaID)
	}
	c.Status(http.StatusNoContent)
}

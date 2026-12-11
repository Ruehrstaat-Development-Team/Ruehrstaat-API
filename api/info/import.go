package info

import (
	stderrors "errors"
	"net/http"
	"strings"

	"ruehrstaat-backend/api/dtoerr"
	"ruehrstaat-backend/auth"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/info"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type importDocumentBody struct {
	// Optional. The client may choose the IDs, so documents of one import can link to each other.
	ID         *uuid.UUID              `json:"id"`
	Title      string                  `json:"title"`
	Summary    string                  `json:"summary"`
	Category   entities.InfoCategory   `json:"category"`
	Visibility entities.InfoVisibility `json:"visibility"`
	Blocks     []info.ImportBlock      `json:"blocks"`
}

type importBody struct {
	Documents []importDocumentBody `json:"documents"`
}

type importResponse struct {
	Documents []*documentResponse `json:"documents"`
}

type importPlan struct {
	doc    *entities.InfoDocument
	blocks []info.FlatBlock
}

// importDocuments creates whole documents, blocks included, in one transaction: all of them or none.
// Image blocks are created empty; their images are uploaded afterwards (PUT …/blocks/:blockId/image).
func importDocuments(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, info.MaxImportBytes)
	body := importBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		var tooLarge *http.MaxBytesError
		if stderrors.As(err, &tooLarge) {
			errors.ReturnWithError(c, info.ErrImportTooLarge)
			return
		}
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if len(body.Documents) == 0 {
		errors.ReturnWithError(c, info.ErrImportEmpty)
		return
	}
	if len(body.Documents) > info.MaxImportDocuments {
		errors.ReturnWithError(c, info.ErrImportTooLarge)
		return
	}

	plans := make([]importPlan, 0, len(body.Documents))
	ids := map[uuid.UUID]bool{}
	for _, d := range body.Documents {
		for _, check := range []*errors.RstError{validateTitle(d.Title), validateSummary(d.Summary)} {
			if check != nil {
				errors.ReturnWithError(c, check)
				return
			}
		}
		if !entities.IsValidInfoCategory(d.Category) {
			errors.ReturnWithError(c, info.ErrInvalidCategory)
			return
		}
		if !entities.IsValidInfoVisibility(d.Visibility) {
			errors.ReturnWithError(c, info.ErrInvalidVisibility)
			return
		}
		blocks, rstErr := info.FlattenImport(d.Blocks)
		if rstErr != nil {
			errors.ReturnWithError(c, rstErr)
			return
		}
		doc := &entities.InfoDocument{
			Title:       strings.TrimSpace(d.Title),
			Summary:     strings.TrimSpace(d.Summary),
			Category:    d.Category,
			Visibility:  d.Visibility,
			CreatedByID: user.ID,
			UpdatedByID: user.ID,
		}
		if d.ID != nil {
			if *d.ID == uuid.Nil || ids[*d.ID] {
				errors.ReturnWithError(c, info.ErrInvalidID)
				return
			}
			ids[*d.ID] = true
			doc.ID = *d.ID
		}
		plans = append(plans, importPlan{doc: doc, blocks: blocks})
	}

	resp := importResponse{Documents: make([]*documentResponse, 0, len(plans))}
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		if len(ids) > 0 {
			wanted := make([]uuid.UUID, 0, len(ids))
			for id := range ids {
				wanted = append(wanted, id)
			}
			var taken int64
			if err := tx.Model(&entities.InfoDocument{}).Where("id IN ?", wanted).Count(&taken).Error; err != nil {
				return internal(c, err)
			}
			if taken > 0 {
				return info.ErrDocumentExists
			}
		}
		// Every document first, so links between the imported documents find their targets.
		for _, plan := range plans {
			if err := tx.Create(plan.doc).Error; err != nil {
				return internal(c, err)
			}
		}
		for _, plan := range plans {
			if err := createImportedBlocks(tx, plan); err != nil {
				return internal(c, err)
			}
		}
		for _, plan := range plans {
			built, err := buildDocumentResponse(tx, plan.doc, user)
			if err != nil {
				return internal(c, err)
			}
			resp.Documents = append(resp.Documents, built)
		}
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusCreated, resp)
}

func createImportedBlocks(tx *gorm.DB, plan importPlan) error {
	if len(plan.blocks) == 0 {
		return nil
	}
	rows := make([]entities.InfoBlock, len(plan.blocks))
	targets := map[uuid.UUID]bool{}
	for i, b := range plan.blocks {
		rows[i] = entities.InfoBlock{
			ID:         b.ID,
			DocumentID: plan.doc.ID,
			ParentID:   b.ParentID,
			Type:       b.Type,
			Position:   b.Position,
			Heading:    b.Heading,
			Caption:    b.Caption,
			Content:    b.Content,
			Version:    1,
		}
		if b.Parsed != nil {
			rows[i].PlainText = b.Parsed.PlainText
			for _, target := range b.Parsed.LinkTargets {
				targets[target] = true
			}
		}
	}
	if err := tx.CreateInBatches(rows, 200).Error; err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}

	// Record the links whose targets exist, as replaceLinks does for edited blocks.
	wanted := make([]uuid.UUID, 0, len(targets))
	for id := range targets {
		wanted = append(wanted, id)
	}
	existing := []uuid.UUID{}
	if err := tx.Model(&entities.InfoDocument{}).Where("id IN ?", wanted).Pluck("id", &existing).Error; err != nil {
		return err
	}
	found := map[uuid.UUID]bool{}
	for _, id := range existing {
		found[id] = true
	}
	links := []entities.InfoLink{}
	for _, b := range plan.blocks {
		if b.Parsed == nil {
			continue
		}
		for _, target := range b.Parsed.LinkTargets {
			if found[target] {
				links = append(links, entities.InfoLink{FromBlockID: b.ID, ToDocumentID: target, FromDocumentID: plan.doc.ID})
			}
		}
	}
	if len(links) == 0 {
		return nil
	}
	return tx.CreateInBatches(links, 200).Error
}

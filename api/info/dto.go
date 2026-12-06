package info

import (
	"encoding/json"
	"time"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/services/media"

	"github.com/google/uuid"
)

type createDocumentBody struct {
	Title      string                  `json:"title"`
	Summary    string                  `json:"summary"`
	Category   entities.InfoCategory   `json:"category"`
	Visibility entities.InfoVisibility `json:"visibility"`
}

type updateDocumentBody struct {
	Title      *string                  `json:"title"`
	Summary    *string                  `json:"summary"`
	Category   *entities.InfoCategory   `json:"category"`
	Visibility *entities.InfoVisibility `json:"visibility"`
}

type createBlockBody struct {
	Type     entities.InfoBlockType `json:"type"`
	ParentID *uuid.UUID             `json:"parentId"`
	Index    int                    `json:"index"`
}

type updateBlockBody struct {
	Version int              `json:"version" binding:"required"`
	Heading *string          `json:"heading"`
	Content *json.RawMessage `json:"content"`
	Caption *string          `json:"caption"`
}

type moveBlockBody struct {
	ParentID *uuid.UUID `json:"parentId"`
	Index    int        `json:"index"`
}

type userRef struct {
	CmdrName string `json:"cmdrName"`
}

type documentSummary struct {
	ID         uuid.UUID               `json:"id"`
	Title      string                  `json:"title"`
	Summary    string                  `json:"summary"`
	Category   entities.InfoCategory   `json:"category"`
	Visibility entities.InfoVisibility `json:"visibility"`
	CreatedAt  time.Time               `json:"createdAt"`
	UpdatedAt  time.Time               `json:"updatedAt"`
}

type imageResponse struct {
	ID     uuid.UUID  `json:"id"`
	Width  int        `json:"width"`
	Height int        `json:"height"`
	URLs   media.URLs `json:"urls"`
}

type blockResponse struct {
	ID       uuid.UUID              `json:"id"`
	ParentID *uuid.UUID             `json:"parentId"`
	Type     entities.InfoBlockType `json:"type"`
	Position int                    `json:"position"`
	Heading  string                 `json:"heading"`
	Content  json.RawMessage        `json:"content,omitempty"`
	Caption  string                 `json:"caption"`
	Image    *imageResponse         `json:"image"`
	Version  int                    `json:"version"`
}

// linkTarget is a linked document the viewer may read; unreadable or deleted ones are null or missing.
type linkTarget struct {
	Title    string                `json:"title"`
	Category entities.InfoCategory `json:"category"`
}

type documentResponse struct {
	documentSummary
	CreatedBy *userRef               `json:"createdBy"`
	UpdatedBy *userRef               `json:"updatedBy"`
	Blocks    []blockResponse        `json:"blocks"`
	Links     map[string]*linkTarget `json:"links"`
	Backlinks []documentSummary      `json:"backlinks"`
}

type createdBlockResponse struct {
	Document *documentResponse `json:"document"`
	BlockID  uuid.UUID         `json:"blockId"`
}

func summarize(doc *entities.InfoDocument) documentSummary {
	return documentSummary{
		ID:         doc.ID,
		Title:      doc.Title,
		Summary:    doc.Summary,
		Category:   doc.Category,
		Visibility: doc.Visibility,
		CreatedAt:  doc.CreatedAt,
		UpdatedAt:  doc.UpdatedAt,
	}
}

package info

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
)

// Bounds of one import request.
const (
	MaxImportDocuments = 50
	MaxImportBlocks    = 2000
	MaxImportBytes     = 32 << 20
)

// ImportBlock is one block of an imported document, written as a tree: chapters carry their blocks.
type ImportBlock struct {
	Type    entities.InfoBlockType `json:"type"`
	Heading string                 `json:"heading"`
	Content json.RawMessage        `json:"content"`
	Caption string                 `json:"caption"`
	Blocks  []ImportBlock          `json:"blocks"`
}

// FlatBlock is an imported block laid out as a row: parents come before their children.
type FlatBlock struct {
	ID       uuid.UUID
	ParentID *uuid.UUID
	Type     entities.InfoBlockType
	Position int
	Heading  string
	Caption  string
	// Text blocks only.
	Content *string
	Parsed  *ParsedContent
}

// FlattenImport checks an imported block tree against the same rules as the editor (types, fields,
// chapter depth, the TipTap content check) and lays it out as rows with fresh IDs and positions.
func FlattenImport(blocks []ImportBlock) ([]FlatBlock, *errors.RstError) {
	out := []FlatBlock{}
	if err := flatten(blocks, nil, 0, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func flatten(blocks []ImportBlock, parent *uuid.UUID, chapters int, out *[]FlatBlock) *errors.RstError {
	for position, block := range blocks {
		if len(*out) >= MaxImportBlocks {
			return ErrImportTooLarge
		}
		content := bytes.TrimSpace(block.Content)
		hasContent := len(content) > 0 && !bytes.Equal(content, []byte("null"))
		row := FlatBlock{ID: uuid.New(), ParentID: parent, Type: block.Type, Position: position}

		switch block.Type {
		case entities.InfoBlockChapter:
			if hasContent || block.Caption != "" {
				return ErrFieldNotForType
			}
			if utf8.RuneCountInString(block.Heading) > 120 {
				return ErrInvalidHeading
			}
			if chapters+1 > MaxChapterDepth {
				return ErrChapterTooDeep
			}
			row.Heading = block.Heading
		case entities.InfoBlockText:
			if block.Heading != "" || block.Caption != "" {
				return ErrFieldNotForType
			}
			raw := EmptyContent
			if hasContent {
				raw = string(content)
			}
			parsed, err := ParseContent([]byte(raw))
			if err != nil {
				return err
			}
			row.Content = &raw
			row.Parsed = parsed
		case entities.InfoBlockImage:
			if hasContent || block.Heading != "" {
				return ErrFieldNotForType
			}
			if utf8.RuneCountInString(block.Caption) > 300 {
				return ErrInvalidCaption
			}
			row.Caption = block.Caption
		default:
			return ErrInvalidBlockType
		}
		if len(block.Blocks) > 0 && block.Type != entities.InfoBlockChapter {
			return ErrInvalidPlacement // only chapters hold blocks
		}

		*out = append(*out, row)
		if block.Type == entities.InfoBlockChapter {
			id := row.ID
			if err := flatten(block.Blocks, &id, chapters+1, out); err != nil {
				return err
			}
		}
	}
	return nil
}

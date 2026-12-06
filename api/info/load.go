package info

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"ruehrstaat-backend/db"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/info"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func parseID(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		errors.ReturnWithError(c, info.ErrInvalidID)
		return uuid.Nil, false
	}
	return id, true
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

func validateTitle(title string) *errors.RstError {
	if n := runeLen(strings.TrimSpace(title)); n < 1 || n > 120 {
		return info.ErrInvalidTitle
	}
	return nil
}

func validateSummary(summary string) *errors.RstError {
	if runeLen(summary) > 300 {
		return info.ErrInvalidSummary
	}
	return nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// transaction runs fn in a transaction. fn reports domain errors as RstError; other failures become ErrInternal.
func transaction(c *gin.Context, fn func(tx *gorm.DB) *errors.RstError) *errors.RstError {
	var failure *errors.RstError
	err := db.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if e := fn(tx); e != nil {
			failure = e
			return e.Error()
		}
		return nil
	})
	if failure != nil {
		return failure
	}
	if err != nil {
		c.Error(err)
		return info.ErrInternal
	}
	return nil
}

// internal records a database error and returns ErrInternal.
func internal(c *gin.Context, err error) *errors.RstError {
	c.Error(err)
	return info.ErrInternal
}

// findReadableDocument answers 404 both for missing documents and for documents the viewer may not read,
// so their existence isn't revealed.
func findReadableDocument(c *gin.Context, tx *gorm.DB, id uuid.UUID, viewer *entities.User) (*entities.InfoDocument, *errors.RstError) {
	doc := &entities.InfoDocument{}
	if err := tx.Where("id = ?", id).First(doc).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, info.ErrDocumentNotFound
		}
		return nil, internal(c, err)
	}
	if !entities.CanReadInfoVisibility(viewer, doc.Visibility) {
		return nil, info.ErrDocumentNotFound
	}
	return doc, nil
}

// lockDocument serialises structural changes of one document.
func lockDocument(c *gin.Context, tx *gorm.DB, id uuid.UUID) (*entities.InfoDocument, *errors.RstError) {
	doc := &entities.InfoDocument{}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(doc).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, info.ErrDocumentNotFound
		}
		return nil, internal(c, err)
	}
	return doc, nil
}

func touchDocument(tx *gorm.DB, doc *entities.InfoDocument, user *entities.User) error {
	doc.UpdatedByID = user.ID
	doc.UpdatedAt = time.Now()
	return tx.Model(doc).Select("UpdatedByID", "UpdatedAt").Updates(doc).Error
}

func loadTree(tx *gorm.DB, documentID uuid.UUID) (*info.Tree, []entities.InfoBlock, error) {
	blocks := []entities.InfoBlock{}
	if err := tx.Where("document_id = ?", documentID).Find(&blocks).Error; err != nil {
		return nil, nil, err
	}
	nodes := make([]info.Node, len(blocks))
	for i, b := range blocks {
		nodes[i] = info.Node{ID: b.ID, ParentID: b.ParentID, Type: b.Type, Position: b.Position}
	}
	return info.NewTree(nodes), blocks, nil
}

func applyPlacements(tx *gorm.DB, changes map[uuid.UUID]info.Placement) error {
	for id, p := range changes {
		if err := tx.Model(&entities.InfoBlock{}).Where("id = ?", id).
			Updates(map[string]any{"parent_id": p.ParentID, "position": p.Position}).Error; err != nil {
			return err
		}
	}
	return nil
}

// replaceLinks records which documents a text block links to; targets that don't exist are skipped.
func replaceLinks(tx *gorm.DB, block *entities.InfoBlock, targets []uuid.UUID) error {
	if err := tx.Where("from_block_id = ?", block.ID).Delete(&entities.InfoLink{}).Error; err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}
	existing := []uuid.UUID{}
	if err := tx.Model(&entities.InfoDocument{}).Where("id IN ?", targets).Pluck("id", &existing).Error; err != nil {
		return err
	}
	for _, target := range existing {
		link := entities.InfoLink{FromBlockID: block.ID, ToDocumentID: target, FromDocumentID: block.DocumentID}
		if err := tx.Create(&link).Error; err != nil {
			return err
		}
	}
	return nil
}

func imageFor(asset *entities.MediaAsset, public bool) *imageResponse {
	if asset == nil {
		return nil
	}
	return &imageResponse{ID: asset.ID, Width: asset.Width, Height: asset.Height, URLs: media.URLsFor(asset.ID, public, time.Now())}
}

func blockFor(b *entities.InfoBlock, assets map[uuid.UUID]*entities.MediaAsset, public bool) blockResponse {
	resp := blockResponse{
		ID:       b.ID,
		ParentID: b.ParentID,
		Type:     b.Type,
		Position: b.Position,
		Heading:  b.Heading,
		Caption:  b.Caption,
		Version:  b.Version,
	}
	if b.Content != nil {
		resp.Content = json.RawMessage(*b.Content)
	}
	if b.MediaID != nil {
		resp.Image = imageFor(assets[*b.MediaID], public)
	}
	return resp
}

func loadAssets(tx *gorm.DB, blocks []entities.InfoBlock) (map[uuid.UUID]*entities.MediaAsset, error) {
	ids := []uuid.UUID{}
	for _, b := range blocks {
		if b.MediaID != nil {
			ids = append(ids, *b.MediaID)
		}
	}
	assets := map[uuid.UUID]*entities.MediaAsset{}
	if len(ids) == 0 {
		return assets, nil
	}
	list := []entities.MediaAsset{}
	if err := tx.Where("id IN ?", ids).Find(&list).Error; err != nil {
		return nil, err
	}
	for i := range list {
		assets[list[i].ID] = &list[i]
	}
	return assets, nil
}

func blockResponseFor(tx *gorm.DB, doc *entities.InfoDocument, block *entities.InfoBlock) (*blockResponse, error) {
	assets, err := loadAssets(tx, []entities.InfoBlock{*block})
	if err != nil {
		return nil, err
	}
	resp := blockFor(block, assets, doc.Visibility == entities.InfoVisibilityPublic)
	return &resp, nil
}

func buildDocumentResponse(tx *gorm.DB, doc *entities.InfoDocument, viewer *entities.User) (*documentResponse, error) {
	blocks := []entities.InfoBlock{}
	if err := tx.Where("document_id = ?", doc.ID).Order("position ASC").Find(&blocks).Error; err != nil {
		return nil, err
	}
	assets, err := loadAssets(tx, blocks)
	if err != nil {
		return nil, err
	}
	public := doc.Visibility == entities.InfoVisibilityPublic
	resp := &documentResponse{
		documentSummary: summarize(doc),
		Blocks:          make([]blockResponse, len(blocks)),
		Links:           map[string]*linkTarget{},
		Backlinks:       []documentSummary{},
	}
	for i := range blocks {
		resp.Blocks[i] = blockFor(&blocks[i], assets, public)
	}

	users := []entities.User{}
	if err := tx.Select("id", "cmdr_name").Where("id IN ?", []uuid.UUID{doc.CreatedByID, doc.UpdatedByID}).Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		if u.ID == doc.CreatedByID {
			resp.CreatedBy = &userRef{CmdrName: u.CmdrName}
		}
		if u.ID == doc.UpdatedByID {
			resp.UpdatedBy = &userRef{CmdrName: u.CmdrName}
		}
	}

	targets := []entities.InfoDocument{}
	if err := tx.Where("id IN (?)", tx.Model(&entities.InfoLink{}).Select("to_document_id").Where("from_document_id = ?", doc.ID)).
		Find(&targets).Error; err != nil {
		return nil, err
	}
	for _, target := range targets {
		if entities.CanReadInfoVisibility(viewer, target.Visibility) {
			resp.Links[target.ID.String()] = &linkTarget{Title: target.Title, Category: target.Category}
		} else {
			resp.Links[target.ID.String()] = nil
		}
	}

	sources := []entities.InfoDocument{}
	if err := tx.Where("id IN (?)", tx.Model(&entities.InfoLink{}).Select("from_document_id").Where("to_document_id = ?", doc.ID)).
		Where("id <> ? AND visibility IN ?", doc.ID, entities.ReadableInfoVisibilities(viewer)).
		Order("title ASC").Find(&sources).Error; err != nil {
		return nil, err
	}
	for i := range sources {
		resp.Backlinks = append(resp.Backlinks, summarize(&sources[i]))
	}
	return resp, nil
}

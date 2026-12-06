package info

import (
	goerrors "errors"
	"net/http"
	"path/filepath"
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
	"gorm.io/gorm/clause"
)

// structuralChange runs a change of a document's tree under the document lock and answers with the whole document.
func structuralChange(c *gin.Context, user *entities.User, documentID uuid.UUID, change func(tx *gorm.DB, doc *entities.InfoDocument, tree *info.Tree) *errors.RstError) (*documentResponse, *errors.RstError) {
	var resp *documentResponse
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		doc, err := lockDocument(c, tx, documentID)
		if err != nil {
			return err
		}
		tree, _, loadErr := loadTree(tx, doc.ID)
		if loadErr != nil {
			return internal(c, loadErr)
		}
		if err := change(tx, doc, tree); err != nil {
			return err
		}
		if err := touchDocument(tx, doc, user); err != nil {
			return internal(c, err)
		}
		built, buildErr := buildDocumentResponse(tx, doc, user)
		if buildErr != nil {
			return internal(c, buildErr)
		}
		resp = built
		return nil
	})
	return resp, rstErr
}

func createBlock(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	documentID, ok := parseID(c, "id")
	if !ok {
		return
	}
	body := createBlockBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}
	if !entities.IsValidInfoBlockType(body.Type) {
		errors.ReturnWithError(c, info.ErrInvalidBlockType)
		return
	}

	block := &entities.InfoBlock{DocumentID: documentID, ParentID: body.ParentID, Type: body.Type}
	if body.Type == entities.InfoBlockText {
		content := info.EmptyContent
		block.Content = &content
	}
	resp, rstErr := structuralChange(c, user, documentID, func(tx *gorm.DB, doc *entities.InfoDocument, tree *info.Tree) *errors.RstError {
		if err := tree.CheckPlacement(nil, body.Type, body.ParentID); err != nil {
			return err
		}
		position, shifted := tree.Insert(body.ParentID, body.Index)
		if err := applyPlacements(tx, shifted); err != nil {
			return internal(c, err)
		}
		block.Position = position
		if err := tx.Create(block).Error; err != nil {
			return internal(c, err)
		}
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusCreated, createdBlockResponse{Document: resp, BlockID: block.ID})
}

func moveBlock(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	documentID, ok := parseID(c, "id")
	if !ok {
		return
	}
	blockID, ok := parseID(c, "blockId")
	if !ok {
		return
	}
	body := moveBlockBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	resp, rstErr := structuralChange(c, user, documentID, func(tx *gorm.DB, doc *entities.InfoDocument, tree *info.Tree) *errors.RstError {
		node := tree.Get(blockID)
		if node == nil {
			return info.ErrBlockNotFound
		}
		if err := tree.CheckPlacement(&blockID, node.Type, body.ParentID); err != nil {
			return err
		}
		if err := applyPlacements(tx, tree.Move(blockID, body.ParentID, body.Index)); err != nil {
			return internal(c, err)
		}
		return nil
	})
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// deleteBlock removes a block with everything nested in it, including their images.
func deleteBlock(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	documentID, ok := parseID(c, "id")
	if !ok {
		return
	}
	blockID, ok := parseID(c, "blockId")
	if !ok {
		return
	}

	mediaIDs := []uuid.UUID{}
	resp, rstErr := structuralChange(c, user, documentID, func(tx *gorm.DB, doc *entities.InfoDocument, tree *info.Tree) *errors.RstError {
		if tree.Get(blockID) == nil {
			return info.ErrBlockNotFound
		}
		subtree := tree.Subtree(blockID)
		if err := tx.Model(&entities.InfoBlock{}).Where("id IN ? AND media_id IS NOT NULL", subtree).Pluck("media_id", &mediaIDs).Error; err != nil {
			return internal(c, err)
		}
		shifted := tree.Remove(blockID)
		// Links from these blocks go with them (ON DELETE CASCADE).
		if err := tx.Where("id IN ?", subtree).Delete(&entities.InfoBlock{}).Error; err != nil {
			return internal(c, err)
		}
		if err := applyPlacements(tx, shifted); err != nil {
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
		mediaIDs = nil
		errors.ReturnWithError(c, rstErr)
		return
	}
	for _, mediaID := range mediaIDs {
		media.Remove(mediaID)
	}
	c.JSON(http.StatusOK, resp)
}

// updateBlock changes a block's heading, text or caption. `version` must be the version the edit is
// based on; when someone else saved in between, the edit is refused with ErrBlockVersionConflict.
func updateBlock(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	documentID, ok := parseID(c, "id")
	if !ok {
		return
	}
	blockID, ok := parseID(c, "blockId")
	if !ok {
		return
	}
	body := updateBlockBody{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(err)
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	fields := 0
	for _, set := range []bool{body.Heading != nil, body.Content != nil, body.Caption != nil} {
		if set {
			fields++
		}
	}
	if fields != 1 {
		errors.ReturnWithError(c, dtoerr.InvalidDTO)
		return
	}

	var resp *blockResponse
	rstErr := transaction(c, func(tx *gorm.DB) *errors.RstError {
		doc := &entities.InfoDocument{}
		if err := tx.Where("id = ?", documentID).First(doc).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return info.ErrDocumentNotFound
			}
			return internal(c, err)
		}
		block := &entities.InfoBlock{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND document_id = ?", blockID, documentID).First(block).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return info.ErrBlockNotFound
			}
			return internal(c, err)
		}

		updates := map[string]any{}
		var parsed *info.ParsedContent
		switch {
		case body.Heading != nil:
			if block.Type != entities.InfoBlockChapter {
				return info.ErrFieldNotForType
			}
			if runeLen(*body.Heading) > 120 {
				return info.ErrInvalidHeading
			}
			updates["heading"] = *body.Heading
		case body.Content != nil:
			if block.Type != entities.InfoBlockText {
				return info.ErrFieldNotForType
			}
			var err *errors.RstError
			if parsed, err = info.ParseContent(*body.Content); err != nil {
				return err
			}
			updates["content"] = string(*body.Content)
			updates["plain_text"] = parsed.PlainText
		case body.Caption != nil:
			if block.Type != entities.InfoBlockImage {
				return info.ErrFieldNotForType
			}
			if runeLen(*body.Caption) > 300 {
				return info.ErrInvalidCaption
			}
			updates["caption"] = *body.Caption
		}
		if block.Version != body.Version {
			return info.ErrBlockVersionConflict
		}

		updates["version"] = block.Version + 1
		if err := tx.Model(block).Updates(updates).Error; err != nil {
			return internal(c, err)
		}
		if parsed != nil {
			if err := replaceLinks(tx, block, parsed.LinkTargets); err != nil {
				return internal(c, err)
			}
		}
		if err := touchDocument(tx, doc, user); err != nil {
			return internal(c, err)
		}
		if err := tx.Where("id = ?", block.ID).First(block).Error; err != nil {
			return internal(c, err)
		}
		built, err := blockResponseFor(tx, doc, block)
		if err != nil {
			return internal(c, err)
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

// uploadBlockImage sets or replaces the image of an image block (multipart field `file`).
func uploadBlockImage(c *gin.Context) {
	user, authErr := auth.RequireSessionBoundStaff(c)
	if authErr != nil {
		errors.ReturnWithError(c, authErr)
		return
	}
	documentID, ok := parseID(c, "id")
	if !ok {
		return
	}
	blockID, ok := parseID(c, "blockId")
	if !ok {
		return
	}
	if !media.Enabled() {
		errors.ReturnWithError(c, media.ErrUploadsDisabled)
		return
	}

	block := &entities.InfoBlock{}
	if err := db.DB.WithContext(c.Request.Context()).Where("id = ? AND document_id = ?", blockID, documentID).First(block).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			errors.ReturnWithError(c, info.ErrBlockNotFound)
			return
		}
		errors.ReturnWithError(c, internal(c, err))
		return
	}
	if block.Type != entities.InfoBlockImage {
		errors.ReturnWithError(c, info.ErrNotAnImageBlock)
		return
	}
	if err := media.CheckUploadRate(c.Request.Context(), user.ID); err != nil {
		errors.ReturnWithError(c, err)
		return
	}

	asset, rstErr := ingestUpload(c, user, entities.MediaPurposeInfo)
	if rstErr != nil {
		errors.ReturnWithError(c, rstErr)
		return
	}

	var resp *blockResponse
	var replaced *uuid.UUID
	rstErr = transaction(c, func(tx *gorm.DB) *errors.RstError {
		doc, err := lockDocument(c, tx, documentID)
		if err != nil {
			return err
		}
		locked := &entities.InfoBlock{}
		if err := tx.Where("id = ? AND document_id = ?", blockID, documentID).First(locked).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return info.ErrBlockNotFound
			}
			return internal(c, err)
		}
		if err := tx.Create(asset).Error; err != nil {
			return internal(c, err)
		}
		// Copy the old ID: the update below writes the new one into locked.MediaID.
		if locked.MediaID != nil {
			previous := *locked.MediaID
			replaced = &previous
		}
		if err := tx.Model(locked).Updates(map[string]any{"media_id": asset.ID, "version": locked.Version + 1}).Error; err != nil {
			return internal(c, err)
		}
		if replaced != nil {
			if err := tx.Where("id = ?", *replaced).Delete(&entities.MediaAsset{}).Error; err != nil {
				return internal(c, err)
			}
		}
		if err := touchDocument(tx, doc, user); err != nil {
			return internal(c, err)
		}
		if err := tx.Where("id = ?", blockID).First(locked).Error; err != nil {
			return internal(c, err)
		}
		built, buildErr := blockResponseFor(tx, doc, locked)
		if buildErr != nil {
			return internal(c, buildErr)
		}
		resp = built
		return nil
	})
	if rstErr != nil {
		media.Remove(asset.ID)
		errors.ReturnWithError(c, rstErr)
		return
	}
	if replaced != nil {
		media.Remove(*replaced)
	}
	c.JSON(http.StatusOK, resp)
}

// ingestUpload reads the multipart `file`, checks it and stores its files. The returned asset is not
// saved yet: create it in the transaction that uses it, and call media.Remove if that fails.
func ingestUpload(c *gin.Context, user *entities.User, purpose entities.MediaPurpose) (*entities.MediaAsset, *errors.RstError) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, media.MaxBytes()+1<<20)
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		var tooLarge *http.MaxBytesError
		if goerrors.As(err, &tooLarge) {
			return nil, media.ErrImageTooLarge
		}
		return nil, media.ErrMissingFile
	}
	defer file.Close()

	ingested, rstErr := media.Ingest(c.Request.Context(), file)
	if rstErr != nil {
		return nil, rstErr
	}
	asset := &entities.MediaAsset{
		ID:           uuid.New(),
		Purpose:      purpose,
		ContentType:  ingested.ContentType,
		OriginalName: originalName(header.Filename),
		SizeBytes:    int64(len(ingested.Original)),
		Width:        ingested.Width,
		Height:       ingested.Height,
		CreatedByID:  user.ID,
	}
	if err := media.Save(asset.ID, ingested); err != nil {
		c.Error(err)
		return nil, media.ErrMediaStorage
	}
	return asset, nil
}

func originalName(name string) string {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, `\`, "/")))
	if name == "." || name == "/" {
		return ""
	}
	runes := []rune(name)
	if len(runes) > 255 {
		runes = runes[:255]
	}
	return string(runes)
}

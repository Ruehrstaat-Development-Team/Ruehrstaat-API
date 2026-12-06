package media

import (
	goerrors "errors"
	"net/http"
	"path/filepath"
	"strings"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"
	"ruehrstaat-backend/services/media"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// LimitUploadBody caps the request body at the largest accepted image plus room for the other form
// fields. Call it before reading any multipart field.
func LimitUploadBody(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, media.MaxBytes()+1<<20)
}

// ParseUploadForm limits and parses a multipart upload, so its text fields can be read before the file is processed.
func ParseUploadForm(c *gin.Context) *errors.RstError {
	LimitUploadBody(c)
	if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if goerrors.As(err, &tooLarge) {
			return media.ErrImageTooLarge
		}
		return media.ErrMissingFile
	}
	return nil
}

// IngestUpload reads the multipart `file`, checks it and stores its files. The returned asset is not
// saved yet: create it in the transaction that uses it, and call media.Remove if that fails.
func IngestUpload(c *gin.Context, user *entities.User, purpose entities.MediaPurpose) (*entities.MediaAsset, *errors.RstError) {
	if c.Request.MultipartForm == nil {
		LimitUploadBody(c)
	}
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

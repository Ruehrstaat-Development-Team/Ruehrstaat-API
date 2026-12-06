package media

import (
	"fmt"
	"os"
	"path/filepath"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
)

// Variant is one stored size of an image.
type Variant string

const (
	VariantThumb    Variant = "thumb"
	VariantDisplay  Variant = "display"
	VariantOriginal Variant = "original"
)

func ParseVariant(value string) (Variant, bool) {
	switch Variant(value) {
	case VariantThumb, VariantDisplay, VariantOriginal:
		return Variant(value), true
	}
	return "", false
}

func assetDir(id uuid.UUID) string {
	return filepath.Join(uploadDir, id.String())
}

func originalExt(contentType string) string {
	if ext, ok := acceptedTypes[contentType]; ok {
		return ext
	}
	return "bin"
}

// FilePath is where a variant of an asset is stored, and the content type to serve it with.
func FilePath(asset *entities.MediaAsset, variant Variant) (string, string) {
	switch variant {
	case VariantThumb:
		return filepath.Join(assetDir(asset.ID), "thumb.jpg"), "image/jpeg"
	case VariantDisplay:
		return filepath.Join(assetDir(asset.ID), "display.jpg"), "image/jpeg"
	default:
		return filepath.Join(assetDir(asset.ID), "original."+originalExt(asset.ContentType)), asset.ContentType
	}
}

// Save writes all sizes of an upload. Call it before committing the asset row, and Remove on a failed commit,
// so no row ever points at missing files.
func Save(id uuid.UUID, ing *Ingested) error {
	if !enabled {
		return fmt.Errorf("uploads are disabled")
	}
	dir := assetDir(id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	files := map[string][]byte{
		"original." + ing.Ext: ing.Original,
		"display.jpg":         ing.Display,
		"thumb.jpg":           ing.Thumb,
	}
	for name, data := range files {
		if err := writeAtomically(filepath.Join(dir, name), data); err != nil {
			os.RemoveAll(dir)
			return err
		}
	}
	return nil
}

func writeAtomically(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".upload-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o640); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Remove deletes all files of an asset. Missing files are not an error.
func Remove(id uuid.UUID) {
	if !enabled {
		return
	}
	if err := os.RemoveAll(assetDir(id)); err != nil {
		log.Printf("Failed to remove media files of %s: %v", id, err)
	}
}

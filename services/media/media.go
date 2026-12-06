// Package media stores uploaded images on disk and serves them through signed or public URLs.
package media

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"ruehrstaat-backend/logging"
)

var log = logging.Logger{Package: "media"}

const (
	defaultMaxBytes int64 = 32 << 20
	// MaxPixels bounds the decoded size of an upload (64 MP: a 2x high-resolution 4K screenshot is 33 MP).
	MaxPixels int64 = 64_000_000
)

var (
	uploadDir string
	maxBytes  = defaultMaxBytes
	enabled   bool
)

// Init configures the upload directory. Without a directory, uploads are refused with ErrUploadsDisabled
// rather than written somewhere that does not survive a redeploy.
func Init(dir string, maxBytesSetting string, signingSecret string) error {
	if err := initSigning(signingSecret); err != nil {
		return err
	}

	if maxBytesSetting = strings.TrimSpace(maxBytesSetting); maxBytesSetting != "" {
		parsed, err := strconv.ParseInt(maxBytesSetting, 10, 64)
		if err != nil || parsed <= 0 {
			return fmt.Errorf("UPLOAD_MAX_BYTES must be a positive number of bytes, got %q", maxBytesSetting)
		}
		maxBytes = parsed
	}

	dir = strings.TrimSpace(dir)
	if dir == "" {
		log.Println("UPLOAD_DIR is not set: image uploads are disabled")
		enabled = false
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create UPLOAD_DIR: %w", err)
	}
	probe, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("UPLOAD_DIR is not writable: %w", err)
	}
	probe.Close()
	os.Remove(probe.Name())

	absolute, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve UPLOAD_DIR: %w", err)
	}
	uploadDir = absolute
	enabled = true
	return nil
}

// Enabled reports whether uploads can be stored.
func Enabled() bool { return enabled }

// MaxBytes is the largest accepted upload.
func MaxBytes() int64 { return maxBytes }

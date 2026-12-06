package media

import "ruehrstaat-backend/errors"

var ErrPackageMedia = errors.NewPackage("Media", "M")

// codes
// 1xxx - invalid something
// 2xxx - not found
// 5xxx - server error
// 9xxx - other

var (
	ErrInvalidImage       = errors.New(1001, *ErrPackageMedia, 400, "", "The file is not a PNG, JPEG or WebP image")
	ErrImageTooLarge      = errors.New(1002, *ErrPackageMedia, 413, "", "The image file is too large")
	ErrImageTooManyPixels = errors.New(1003, *ErrPackageMedia, 400, "", "The image has too many pixels")
	ErrMissingFile        = errors.New(1004, *ErrPackageMedia, 400, "", "No image file was uploaded")
	ErrInvalidMediaID     = errors.New(1005, *ErrPackageMedia, 400, "", "Invalid media ID")
	ErrInvalidVariant     = errors.New(1006, *ErrPackageMedia, 400, "", "Invalid image size")

	ErrMediaNotFound = errors.New(2001, *ErrPackageMedia, 404, "", "Image not found")

	ErrMediaStorage    = errors.NewWithInternalMessage(5001, *ErrPackageMedia, 500, "", "The image could not be stored", "In sentry there might be a more detailed error above")
	ErrUploadsDisabled = errors.New(5002, *ErrPackageMedia, 503, "", "Image uploads are not configured on this server")

	ErrUploadRateLimited = errors.New(9001, *ErrPackageMedia, 429, "", "Too many uploads, try again later")
)

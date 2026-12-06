package gallery

import "ruehrstaat-backend/errors"

var ErrPackageGallery = errors.NewPackage("Gallery", "G")

// codes
// 1xxx - invalid something
// 2xxx - not found
// 4xxx - not allowed
// 5xxx - server error

var (
	ErrInvalidID          = errors.New(1001, *ErrPackageGallery, 400, "", "Invalid ID")
	ErrInvalidTitle       = errors.New(1002, *ErrPackageGallery, 400, "", "The title must be at most 120 characters long")
	ErrInvalidDescription = errors.New(1003, *ErrPackageGallery, 400, "", "The description must be at most 1000 characters long")
	ErrInvalidAlbumTitle  = errors.New(1004, *ErrPackageGallery, 400, "", "The album title must be 1 to 120 characters long")
	ErrInvalidCursor      = errors.New(1005, *ErrPackageGallery, 400, "", "Invalid page cursor")
	ErrCoverNotInAlbum    = errors.New(1006, *ErrPackageGallery, 400, "", "The cover must be an image of this album")

	ErrImageNotFound   = errors.New(2001, *ErrPackageGallery, 404, "", "Image not found")
	ErrAlbumNotFound   = errors.New(2002, *ErrPackageGallery, 404, "", "Album not found")
	ErrCarrierNotFound = errors.New(2003, *ErrPackageGallery, 404, "", "Carrier not found")

	ErrMembersOnly = errors.New(4001, *ErrPackageGallery, 403, "", "Only squadron members can upload images")
	ErrNotOwner    = errors.New(4002, *ErrPackageGallery, 403, "", "You can only change your own images")
	ErrHideStaff   = errors.New(4003, *ErrPackageGallery, 403, "", "Only staff can hide images")

	ErrInternal = errors.NewWithInternalMessage(5001, *ErrPackageGallery, 500, "", "Internal Server Error", "In sentry there might be a more detailed error above")
)

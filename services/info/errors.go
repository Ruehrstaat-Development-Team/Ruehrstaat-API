package info

import "ruehrstaat-backend/errors"

var ErrPackageInfo = errors.NewPackage("Info", "I")

// codes
// 1xxx - invalid something
// 2xxx - not found
// 3xxx - conflict
// 5xxx - server error

var (
	ErrInvalidTitle      = errors.New(1001, *ErrPackageInfo, 400, "", "The title must be 1 to 120 characters long")
	ErrInvalidSummary    = errors.New(1002, *ErrPackageInfo, 400, "", "The summary must be at most 300 characters long")
	ErrInvalidCategory   = errors.New(1003, *ErrPackageInfo, 400, "", "Invalid category")
	ErrInvalidVisibility = errors.New(1004, *ErrPackageInfo, 400, "", "Invalid visibility")
	ErrInvalidBlockType  = errors.New(1005, *ErrPackageInfo, 400, "", "Invalid block type")
	ErrInvalidPlacement  = errors.New(1006, *ErrPackageInfo, 400, "", "The block can't be placed there")
	ErrChapterTooDeep    = errors.New(1007, *ErrPackageInfo, 400, "", "Chapters can be nested at most three levels deep")
	ErrInvalidContent    = errors.New(1008, *ErrPackageInfo, 400, "", "The text contains content that can't be saved")
	ErrContentTooLarge   = errors.New(1009, *ErrPackageInfo, 413, "", "The text block is too large")
	ErrInvalidHeading    = errors.New(1010, *ErrPackageInfo, 400, "", "The chapter title must be at most 120 characters long")
	ErrInvalidCaption    = errors.New(1011, *ErrPackageInfo, 400, "", "The caption must be at most 300 characters long")
	ErrFieldNotForType   = errors.New(1012, *ErrPackageInfo, 400, "", "This change doesn't apply to this kind of block")
	ErrInvalidID         = errors.New(1013, *ErrPackageInfo, 400, "", "Invalid ID")
	ErrNotAnImageBlock   = errors.New(1014, *ErrPackageInfo, 400, "", "Only image blocks take an image")
	ErrImportTooLarge    = errors.New(1015, *ErrPackageInfo, 413, "", "The import is too large")
	ErrImportEmpty       = errors.New(1016, *ErrPackageInfo, 400, "", "There is nothing to import")

	ErrDocumentNotFound = errors.New(2001, *ErrPackageInfo, 404, "", "Document not found")
	ErrBlockNotFound    = errors.New(2002, *ErrPackageInfo, 404, "", "Block not found")

	ErrBlockVersionConflict = errors.New(3001, *ErrPackageInfo, 409, "", "Someone else changed this block in the meantime")
	ErrDocumentExists       = errors.New(3002, *ErrPackageInfo, 409, "", "A document with this ID already exists")

	ErrInternal = errors.NewWithInternalMessage(5001, *ErrPackageInfo, 500, "", "Internal Server Error", "In sentry there might be a more detailed error above")
)

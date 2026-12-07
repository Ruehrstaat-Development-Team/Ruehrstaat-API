package colonisation

import "ruehrstaat-backend/errors"

var ErrPackageColonisation = errors.NewPackage("Colonisation", "CO")

// codes
// 1xxx - invalid something
// 2xxx - not found
// 3xxx - conflict
// 4xxx - not allowed
// 5xxx - server error

var (
	ErrInvalidID          = errors.New(1001, *ErrPackageColonisation, 400, "", "Invalid ID")
	ErrInvalidName        = errors.New(1002, *ErrPackageColonisation, 400, "", "The name must be 1 to 120 characters long")
	ErrUnknownCommodity   = errors.New(1003, *ErrPackageColonisation, 400, "", "Unknown commodity")
	ErrDuplicateCommodity = errors.New(1004, *ErrPackageColonisation, 400, "", "A commodity is listed twice")
	ErrInvalidStatus      = errors.New(1005, *ErrPackageColonisation, 400, "", "Invalid project status")
	ErrNoRequirements     = errors.New(1006, *ErrPackageColonisation, 400, "", "Link a construction site or list the required commodities")

	ErrProjectNotFound = errors.New(2001, *ErrPackageColonisation, 404, "", "Project not found")
	ErrSiteNotFound    = errors.New(2002, *ErrPackageColonisation, 404, "", "Nobody has docked at this construction site with the desktop app yet")
	ErrCarrierNotFound = errors.New(2003, *ErrPackageColonisation, 404, "", "Carrier not found")

	ErrMembersOnly     = errors.New(4001, *ErrPackageColonisation, 403, "", "Only squadron members can take part in colonisation projects")
	ErrNotProjectLead  = errors.New(4002, *ErrPackageColonisation, 403, "", "Only the project's creator and staff can change it")
	ErrNotCarrierOwner = errors.New(4003, *ErrPackageColonisation, 403, "", "Only the carrier's owner and staff can add or remove it")
	ErrRateLimited     = errors.New(4004, *ErrPackageColonisation, 429, "", "Too many updates; try again in a minute")

	ErrInternal = errors.NewWithInternalMessage(5001, *ErrPackageColonisation, 500, "", "Internal Server Error", "In sentry there might be a more detailed error above")
)

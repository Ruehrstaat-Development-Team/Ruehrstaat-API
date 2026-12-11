package logistics

import "ruehrstaat-backend/errors"

var ErrPackageLogistics = errors.NewPackage("Logistics", "LG")

// codes
// 1xxx - invalid something
// 2xxx - not found
// 3xxx - conflict
// 4xxx - not allowed
// 5xxx - server error

var (
	ErrInvalidID          = errors.New(1001, *ErrPackageLogistics, 400, "", "Invalid ID")
	ErrInvalidName        = errors.New(1002, *ErrPackageLogistics, 400, "", "The name must be 1 to 120 characters long")
	ErrUnknownCommodity   = errors.New(1003, *ErrPackageLogistics, 400, "", "Unknown commodity")
	ErrDuplicateCommodity = errors.New(1004, *ErrPackageLogistics, 400, "", "A commodity is listed twice")
	ErrInvalidStatus      = errors.New(1005, *ErrPackageLogistics, 400, "", "Invalid operation status")
	ErrNoTargets          = errors.New(1006, *ErrPackageLogistics, 400, "", "Link a construction site or list the commodities")
	ErrInvalidType        = errors.New(1007, *ErrPackageLogistics, 400, "", "Invalid operation type")
	ErrInvalidPhase       = errors.New(1008, *ErrPackageLogistics, 400, "", "This operation has no such phase")
	ErrInvalidWindow      = errors.New(1009, *ErrPackageLogistics, 400, "", "The event must end after it starts")
	ErrInvalidTarget      = errors.New(1010, *ErrPackageLogistics, 400, "", "Give an amount or choose \"as much as possible\"")
	ErrNotGoalOperation   = errors.New(1011, *ErrPackageLogistics, 400, "", "Only community goal operations deliver to a community goal")
	ErrOtherCarriersRoute = errors.New(1012, *ErrPackageLogistics, 400, "", "The timetable belongs to another carrier")

	ErrOperationNotFound = errors.New(2001, *ErrPackageLogistics, 404, "", "Operation not found")
	ErrSiteNotFound      = errors.New(2002, *ErrPackageLogistics, 404, "", "Nobody has docked at this construction site with the desktop app yet")
	ErrCarrierNotFound   = errors.New(2003, *ErrPackageLogistics, 404, "", "Carrier not found")
	ErrCarrierNotJoined  = errors.New(2004, *ErrPackageLogistics, 404, "", "The carrier isn't part of this operation")
	ErrGoalNotFound      = errors.New(2005, *ErrPackageLogistics, 404, "", "No member's desktop app has reported this community goal yet")
	ErrRouteNotFound     = errors.New(2006, *ErrPackageLogistics, 404, "", "Timetable not found")

	ErrMembersOnly     = errors.New(4001, *ErrPackageLogistics, 403, "", "Only squadron members can take part in logistics operations")
	ErrNotLead         = errors.New(4002, *ErrPackageLogistics, 403, "", "Only the operation's creator and staff can change it")
	ErrNotCarrierOwner = errors.New(4003, *ErrPackageLogistics, 403, "", "Only the carrier's owner and staff can add or remove it")
	ErrRateLimited     = errors.New(4004, *ErrPackageLogistics, 429, "", "Too many updates; try again in a minute")
	ErrCannotMovePhase = errors.New(4005, *ErrPackageLogistics, 403, "", "Only the creator, staff and owners of the operation's carriers can move its phase")
	ErrCannotLinkRoute = errors.New(4006, *ErrPackageLogistics, 403, "", "Only the carrier's owner, an admin and the operation's creator can link its timetable")

	ErrInternal = errors.NewWithInternalMessage(5001, *ErrPackageLogistics, 500, "", "Internal Server Error", "In sentry there might be a more detailed error above")
)

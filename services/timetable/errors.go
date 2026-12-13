package timetable

import "ruehrstaat-backend/errors"

var ErrPackageTimetable = errors.NewPackage("Timetable", "TT")

// codes
// 1xxx - invalid something
// 2xxx - not found
// 4xxx - not allowed
// 5xxx - server error

var (
	ErrInvalidID          = errors.New(1001, *ErrPackageTimetable, 400, "", "Invalid ID")
	ErrInvalidRoute       = errors.New(1002, *ErrPackageTimetable, 400, "", "This is not a spansh fleet carrier route")
	ErrRouteNotReady      = errors.New(1003, *ErrPackageTimetable, 400, "", "Spansh hasn't finished plotting this route yet")
	ErrInvalidLink        = errors.New(1004, *ErrPackageTimetable, 400, "", "Paste a spansh fleet carrier results link")
	ErrInvalidName        = errors.New(1005, *ErrPackageTimetable, 400, "", "The name must be 1 to 120 characters long")
	ErrInvalidStop        = errors.New(1006, *ErrPackageTimetable, 400, "", "Only stops between the start and the end can be layovers")
	ErrInvalidNote        = errors.New(1007, *ErrPackageTimetable, 400, "", "A note can be at most 140 characters long")
	ErrInvalidNotice      = errors.New(1008, *ErrPackageTimetable, 400, "", "Unknown notice")
	ErrInvalidStatus      = errors.New(1009, *ErrPackageTimetable, 400, "", "Invalid timetable status")
	ErrDepartureLocked    = errors.New(1010, *ErrPackageTimetable, 400, "", "The carrier has left already; its departure can't change any more")
	ErrStopPassed         = errors.New(1011, *ErrPackageTimetable, 400, "", "The carrier has passed this stop already")
	ErrNoRouteOrLink      = errors.New(1012, *ErrPackageTimetable, 400, "", "Upload a spansh export or paste its link")
	ErrSpanshUnavailable  = errors.New(1013, *ErrPackageTimetable, 502, "", "Spansh didn't answer; try again or upload the export")
	ErrUnknownStart       = errors.New(1014, *ErrPackageTimetable, 400, "", "Spansh doesn't know the system to start from")
	ErrUnknownDestination = errors.New(1015, *ErrPackageTimetable, 400, "", "Spansh doesn't know one of the destinations")
	ErrNoRoute            = errors.New(1016, *ErrPackageTimetable, 400, "", "Spansh couldn't plot this route")
	ErrInvalidSystems     = errors.New(1017, *ErrPackageTimetable, 400, "", "A route needs a start and 1 to 19 destinations, each another system than the one before")
	ErrInvalidCapacity    = errors.New(1018, *ErrPackageTimetable, 400, "", "The used capacity must be between 0 and 25000 tons")

	ErrTimetableNotFound = errors.New(2001, *ErrPackageTimetable, 404, "", "Timetable not found")
	ErrCarrierNotFound   = errors.New(2002, *ErrPackageTimetable, 404, "", "Carrier not found")
	ErrSpanshNotFound    = errors.New(2003, *ErrPackageTimetable, 404, "", "Spansh doesn't know this route (any more)")

	ErrNotOwner     = errors.New(4001, *ErrPackageTimetable, 403, "", "Only the carrier's owner and admins can change its timetable")
	ErrTooManyPlots = errors.New(4002, *ErrPackageTimetable, 429, "", "Too many requests to spansh; try again later")

	ErrInternal = errors.NewWithInternalMessage(5001, *ErrPackageTimetable, 500, "", "Internal Server Error", "In sentry there might be a more detailed error above")
)

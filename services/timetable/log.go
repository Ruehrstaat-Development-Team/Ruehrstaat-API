// Package timetable keeps carriers' timetables: routes imported from spansh, the owner's plan
// for them (when the carrier departs, where it stays longer), how far the carrier got as the
// members' journals show it, and the jump times predicted from the jumps they reported.
package timetable

import "ruehrstaat-backend/logging"

var log = logging.Logger{Package: "services/timetable"}

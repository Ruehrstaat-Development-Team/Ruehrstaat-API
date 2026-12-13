// Package galaxy holds small rules about Elite's places that several packages share.
package galaxy

import (
	"regexp"
	"strings"
)

// InSystem reports whether location (a system or one of its bodies) lies in system. Bodies
// are named after their system ("Sowiio ABC 1"); the few with their own names ("Earth") are
// not recognised and read as another system. Case doesn't matter.
func InSystem(location, system string) bool {
	location, system = strings.ToLower(strings.TrimSpace(location)), strings.ToLower(strings.TrimSpace(system))
	if location == "" || system == "" {
		return false
	}
	return location == system || strings.HasPrefix(location, system+" ")
}

// proceduralName is a generated system name ("Wregoe NV-T b46-0", "Clookia EG-Y g0") and what
// follows it in the name of a body.
var proceduralName = regexp.MustCompile(`(?i)^(\S.* [a-z]{2}-[a-z] [a-h]\d+(?:-\d+)?)(?: .*)?$`)

// ProceduralSystem takes the system out of a location (a system or one of its bodies) when the
// game generated the system's name. Others can't be told from their bodies' names: "HIP 58832"
// is a system, "Sowiio 1" a planet.
func ProceduralSystem(location string) (string, bool) {
	match := proceduralName.FindStringSubmatch(strings.Join(strings.Fields(location), " "))
	if match == nil {
		return "", false
	}
	return match[1], true
}

// SameName compares station or system names as commanders type them and the journal writes
// them: case, spacing and apostrophes don't matter ("Rackham’s Peak", "rackhams peak" and
// "Rackham's Peak" are one station).
func SameName(a, b string) bool {
	return normalise(a) == normalise(b) && normalise(a) != ""
}

func normalise(name string) string {
	name = strings.NewReplacer("'", "", "’", "", "‘", "", "`", "", "´", "").Replace(name)
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

// Package galaxy holds small rules about Elite's places that several packages share.
package galaxy

import "strings"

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

package entities

import "testing"

func TestCanReadInfoVisibility(t *testing.T) {
	member := &User{IsSquadronMember: true}
	editor := &User{IsEditor: true}
	admin := &User{IsAdmin: true}
	plain := &User{}
	cases := []struct {
		name                   string
		viewer                 *User
		public, members, staff bool
	}{
		{"visitor", nil, true, false, false},
		{"logged in", plain, true, false, false},
		{"member", member, true, true, false},
		{"editor", editor, true, true, true},
		{"admin", admin, true, true, true},
	}
	for _, c := range cases {
		got := [3]bool{
			CanReadInfoVisibility(c.viewer, InfoVisibilityPublic),
			CanReadInfoVisibility(c.viewer, InfoVisibilityMembers),
			CanReadInfoVisibility(c.viewer, InfoVisibilityStaff),
		}
		if got != [3]bool{c.public, c.members, c.staff} {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

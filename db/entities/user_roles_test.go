package entities

import "testing"

func TestIsValidSquadronRank(t *testing.T) {
	for _, rank := range SquadronRanks {
		if !IsValidSquadronRank(rank) {
			t.Fatalf("rank %q should be valid", rank)
		}
	}
	for _, rank := range []SquadronRank{"", "admin", "Ruehrer", "leader"} {
		if IsValidSquadronRank(rank) {
			t.Fatalf("rank %q should be invalid", rank)
		}
	}
}

func TestBeforeSaveDerivesMembershipFromRank(t *testing.T) {
	user := &User{SquadronRank: SquadronRankBrei}
	if err := user.BeforeSave(nil); err != nil {
		t.Fatal(err)
	}
	if !user.IsSquadronMember {
		t.Fatal("a ranked user should be a squadron member")
	}

	user.SquadronRank = SquadronRankNone
	if err := user.BeforeSave(nil); err != nil {
		t.Fatal(err)
	}
	if user.IsSquadronMember {
		t.Fatal("a user without rank should not be a squadron member")
	}
}

func TestBeforeSaveTreatsEmptyRankAsNone(t *testing.T) {
	// A freshly registered user has no rank set on the struct.
	user := &User{}
	if err := user.BeforeSave(nil); err != nil {
		t.Fatal(err)
	}
	if user.IsSquadronMember {
		t.Fatal("a new user without rank should not be a squadron member")
	}
	if user.SquadronRank != SquadronRankNone {
		t.Fatalf("rank = %q, want %q", user.SquadronRank, SquadronRankNone)
	}

	stale := &User{IsSquadronMember: true}
	if err := stale.BeforeSave(nil); err != nil {
		t.Fatal(err)
	}
	if stale.IsSquadronMember {
		t.Fatal("membership without rank should be cleared")
	}
}

func TestStaffAndMembersAccess(t *testing.T) {
	cases := []struct {
		name          string
		user          User
		staff, member bool
	}{
		{"plain user", User{}, false, false},
		{"member", User{IsSquadronMember: true}, false, true},
		{"editor", User{IsEditor: true}, true, true},
		{"admin", User{IsAdmin: true}, true, true},
	}
	for _, c := range cases {
		if got := c.user.IsStaff(); got != c.staff {
			t.Errorf("%s: IsStaff = %v, want %v", c.name, got, c.staff)
		}
		if got := c.user.CanSeeMembersContent(); got != c.member {
			t.Errorf("%s: CanSeeMembersContent = %v, want %v", c.name, got, c.member)
		}
	}
}

func TestHasCommander(t *testing.T) {
	user := &User{CmdrName: "Iron Ladle", AltCmdrNames: []string{"Ladle Two", "Third Spoon"}}
	for _, name := range []string{"Iron Ladle", "iron ladle", " IRON LADLE ", "Ladle Two", "third spoon", "CMDR Third Spoon"} {
		if !user.HasCommander(name) {
			t.Fatalf("%q should be one of the user's commanders", name)
		}
	}
	for _, name := range []string{"", "  ", "Iron", "Ladle Three", "CMDR"} {
		if user.HasCommander(name) {
			t.Fatalf("%q should not be one of the user's commanders", name)
		}
	}
	if (&User{CmdrName: "Iron Ladle"}).HasCommander("Ladle Two") {
		t.Fatal("a user without other commanders matches only the main one")
	}
}

func TestCleanAltCmdrNames(t *testing.T) {
	clean, ok := CleanAltCmdrNames("Iron Ladle", []string{" Ladle Two ", "", "ladle two", "iron ladle", "CMDR Third Spoon", "   "})
	if !ok {
		t.Fatal("the names should be accepted")
	}
	want := []string{"Ladle Two", "Third Spoon"}
	if len(clean) != len(want) || clean[0] != want[0] || clean[1] != want[1] {
		t.Fatalf("clean = %q, want %q", clean, want)
	}

	if clean, ok := CleanAltCmdrNames("Iron Ladle", nil); !ok || clean == nil || len(clean) != 0 {
		t.Fatalf("no names should clean to an empty list, got %q, %v", clean, ok)
	}

	tooLong := ""
	for range 65 {
		tooLong += "x"
	}
	if _, ok := CleanAltCmdrNames("Iron Ladle", []string{tooLong}); ok {
		t.Fatal("a name over 64 characters should be refused")
	}

	many := []string{}
	for i := range MaxAltCmdrNames + 1 {
		many = append(many, "Alt "+string(rune('A'+i)))
	}
	if _, ok := CleanAltCmdrNames("Iron Ladle", many); ok {
		t.Fatal("more than MaxAltCmdrNames should be refused")
	}
	if _, ok := CleanAltCmdrNames("Iron Ladle", many[:MaxAltCmdrNames]); !ok {
		t.Fatal("MaxAltCmdrNames names should be accepted")
	}
}

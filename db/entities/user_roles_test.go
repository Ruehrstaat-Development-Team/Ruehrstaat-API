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

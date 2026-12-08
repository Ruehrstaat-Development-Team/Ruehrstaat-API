package galaxy

import "testing"

func TestInSystem(t *testing.T) {
	cases := []struct {
		location, system string
		want             bool
	}{
		{"HIP 58832", "HIP 58832", true},
		{"hip 58832 a 1", "HIP 58832", true},
		{"HIP 588321", "HIP 58832", false},
		{"Sol", "", false},
		{"", "Sol", false},
	}
	for _, c := range cases {
		if got := InSystem(c.location, c.system); got != c.want {
			t.Errorf("InSystem(%q, %q) = %v, want %v", c.location, c.system, got, c.want)
		}
	}
}

func TestSameName(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"Rackham's Peak", "rackham's peak", true},
		{"Rackham’s Peak", "Rackham's Peak", true},
		{"Rackhams Peak", "Rackham's  Peak ", true},
		{"Rackham's Peak", "Rackham Peak", false},
		{"", "", false},
	}
	for _, c := range cases {
		if got := SameName(c.a, c.b); got != c.want {
			t.Errorf("SameName(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

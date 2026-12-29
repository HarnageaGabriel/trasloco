package selector

import "testing"

func TestGlobADOFoldsAndBacktracks(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"pay*", "Payments", true},
		{"p*ments", "PAYMENTS", true},
		{"*ay*ts", "Payments", true},
		{"a*ab", "aaab", true},
		{"ſ*", "Sales", true},
		{"pay*x", "Payments", false},
	} {
		if got := glob(tc.pattern, tc.name, "", true); got != tc.want {
			t.Errorf("glob(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

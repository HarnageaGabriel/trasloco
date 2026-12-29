package selector

import (
	"regexp"
	"strings"
	"testing"
)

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
		{"*a*ab", "ab", false},
		{"a*a", "a", false},
		{"*a*ab", "aab", true},
	} {
		if got := glob(tc.pattern, tc.name, "", true); got != tc.want {
			t.Errorf("glob(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

// The regexp package is the oracle: every short pattern against every short name.
func TestGlobMatchesRegexp(t *testing.T) {
	var words []string
	for level := []string{""}; len(level[0]) < 5; {
		words = append(words, level...)
		var next []string
		for _, w := range level {
			next = append(next, w+"a", w+"b", w+"*")
		}
		level = next
	}
	for _, pattern := range words {
		re := regexp.MustCompile("^" + strings.ReplaceAll(pattern, "*", ".*") + "$")
		for _, name := range words {
			if strings.Contains(name, "*") {
				continue
			}
			if got, want := glob(pattern, name, "", false), re.MatchString(name); got != want {
				t.Fatalf("glob(%q, %q) = %v, want %v", pattern, name, got, want)
			}
		}
	}
}

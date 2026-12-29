package selector

import "testing"

func TestParseRejectsNamesThatAreNotUTF8(t *testing.T) {
	for _, input := range []string{"github://Acme/%FF", "github://%C3/API", "ado://acme/%80/repo"} {
		if _, err := Parse(input); err == nil {
			t.Errorf("Parse(%q) accepted invalid UTF-8", input)
		}
	}
	for _, input := range []string{"github://Acme/%C3%A9", "github://Acme/id:%FF"} {
		if _, err := Parse(input); err != nil {
			t.Errorf("Parse(%q): %v", input, err)
		}
	}
}

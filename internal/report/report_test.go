package report

import (
	"strings"
	"testing"
)

func TestDecodeRejectsUnknownVersionAndKind(t *testing.T) {
	for _, input := range []string{
		`{"schemaVersion":2,"files":[]}`,
		`{"schemaVersion":1,"kind":"other","files":[]}`,
		`{"schemaVersion":1,"files":[],"unexpected":true}`,
	} {
		if _, err := Decode("result.json", []byte(input)); err == nil {
			t.Fatalf("Decode(%s) accepted invalid input", input)
		}
	}
}

func TestMarkdownEscapesUntrustedStrings(t *testing.T) {
	item, err := Decode("evil|path.json", []byte(`{"schemaVersion":1,"diagnostics":[],"findings":[{"code":"X","severity":"warning","path":"a|b\n<script>","line":1,"column":1,"retiredTask":"[x](javascript:bad)","action":"hello\tworld"}],"warnings":[],"filesScanned":1,"filesSkipped":0,"roots":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := Markdown(&out, []Item{item}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "<script>") || strings.Contains(out.String(), "[x](javascript:bad)") || strings.Contains(out.String(), "a|b") {
		t.Fatalf("unsafe Markdown: %s", out.String())
	}
}

func TestDecodeRejectsTrailingData(t *testing.T) {
	valid := `{"schemaVersion":1,"files":[],"diagnostics":[],"requiredSecrets":[],"dispositions":[],"totals":{}}`
	if _, err := Decode("r.json", []byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{` {}`, ` ]`, ` x`} {
		if _, err := Decode("r.json", []byte(valid+extra)); err == nil {
			t.Errorf("accepted trailing %q", extra)
		}
	}
}

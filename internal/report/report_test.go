package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/convert"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
	"github.com/HarnageaGabriel/trasloco/internal/redact"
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

func TestDecodeRejectsEveryInvalidEnvelope(t *testing.T) {
	tooLarge := make([]byte, MaxInputBytes+1)
	cases := []struct {
		name  string
		input []byte
	}{
		{"too large", tooLarge},
		{"invalid JSON", []byte("{")},
		{"null", []byte("null")},
		{"missing version", []byte(`{"files":[]}`)},
		{"bad version", []byte(`{"schemaVersion":"1","files":[]}`)},
		{"unknown kind", []byte(`{"schemaVersion":1,"kind":"other","files":[]}`)},
		{"ambiguous kind", []byte(`{"schemaVersion":1}`)},
		{"missing convert", []byte(`{"schemaVersion":1,"files":[]}`)},
		{"missing modernize", []byte(`{"schemaVersion":1,"findings":[]}`)},
		{"convert unknown field", []byte(`{"schemaVersion":1,"files":[],"diagnostics":[],"requiredSecrets":[],"dispositions":[],"totals":{},"extra":true}`)},
		{"modernize unknown field", []byte(`{"schemaVersion":1,"diagnostics":[],"findings":[],"warnings":[],"filesScanned":0,"filesSkipped":0,"extra":true}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Decode("result.json", tc.input); err == nil {
				t.Fatal("Decode accepted invalid input")
			}
		})
	}
}

func TestDecodeModernizeAndWrappedResults(t *testing.T) {
	modernize := []byte(`{"schemaVersion":1,"kind":"modernize","diagnostics":[],"findings":[],"warnings":[],"filesScanned":2,"filesSkipped":1,"roots":[]}`)
	item, err := Decode("modernize.json", modernize)
	if err != nil {
		t.Fatal(err)
	}
	if item.Kind != "modernize" || item.Modernize == nil || item.Modernize.FilesScanned != 2 {
		t.Fatalf("decoded modernize item = %#v", item)
	}
	convertInput := []byte(`{"schemaVersion":1,"kind":"convert","files":[],"diagnostics":[],"requiredSecrets":[],"dispositions":[],"totals":{}}`)
	item, err = Decode("convert.json", convertInput)
	if err != nil {
		t.Fatal(err)
	}
	if item.Kind != "convert" || item.Convert == nil {
		t.Fatalf("decoded convert item = %#v", item)
	}
}

func TestJSONValidatesEnvelopeAndRedactsDeterministically(t *testing.T) {
	items := []Item{
		{Kind: "convert", Path: "secret-token/input.yml", Convert: &convert.Report{
			SchemaVersion: 1, Files: []convert.FileReport{{Input: "secret-token/input.yml", Output: "out.yml"}},
			Diagnostics: []convert.DiagnosticSummary{}, RequiredSecrets: []string{"TOKEN"}, Dispositions: []convert.DispositionSummary{},
		}},
	}
	r := redact.New()
	r.Add("secret-token")
	first, err := JSON(items, r)
	if err != nil {
		t.Fatal(err)
	}
	second, err := JSON(items, r)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("JSON output is not deterministic")
	}
	var envelope Document
	if err := json.Unmarshal(first, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.SchemaVersion != SchemaVersion || len(envelope.Reports) != 1 || !strings.HasPrefix(envelope.Reports[0].Path, redact.Replacement()) {
		t.Fatalf("unexpected envelope: %#v", envelope)
	}
	if strings.Contains(string(first), "secret-token") {
		t.Fatalf("JSON leaked redacted value: %s", first)
	}
}

func TestMarkdownRendersConvertAndModernize(t *testing.T) {
	items := []Item{
		{Kind: "convert", Path: "convert.md", Convert: &convert.Report{
			Totals: convert.Totals{Converted: 1, Approximated: 2, Manual: 3},
			Files:  []convert.FileReport{{Input: "a|b", Output: "out", Blocked: true}, {Input: "ok", Output: "done"}},
		}},
		{Kind: "modernize", Path: "modernize.md", Modernize: &ModernizeReport{
			FilesScanned: 4, FilesSkipped: 1,
			Findings: []modernize.Finding{{Path: "a|b", Line: 7, RetiredTask: "old", Action: "replace"}},
		}},
	}
	var out strings.Builder
	if err := Markdown(&out, items, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Trasloco report", "| 1 | 2 | 3 |", "a\\|b", "| blocked |", "| 4 | 1 | 1 |", "| 7 | old | replace |"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("Markdown missing %q:\n%s", want, out.String())
		}
	}
}

func TestMarkdownReturnsWriterError(t *testing.T) {
	if err := Markdown(errorWriter{}, nil, nil); !errors.Is(err, errWriter) {
		t.Fatalf("Markdown error = %v", err)
	}
}

var errWriter = errors.New("write failed")

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errWriter }

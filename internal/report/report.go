// Package report renders persisted convert and modernize results without I/O.
package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/HarnageaGabriel/trasloco/internal/convert"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
	"github.com/HarnageaGabriel/trasloco/internal/redact"
	"github.com/HarnageaGabriel/trasloco/schemas"
)

const (
	// SchemaVersion is the version of the rendered report envelope.
	SchemaVersion = 1
	// MaxInputBytes bounds untrusted persisted result files.
	MaxInputBytes = 10 << 20
)

// ModernizeReport is the persisted modernize JSON shape.
type ModernizeReport struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Diagnostics   []diag.Diagnostic   `json:"diagnostics"`
	Summary       *ModernizeSummary   `json:"summary,omitempty"`
	SummaryText   string              `json:"summaryText,omitempty"`
	Findings      []modernize.Finding `json:"findings"`
	Warnings      []ModernizeWarning  `json:"warnings"`
	FilesScanned  int                 `json:"filesScanned"`
	FilesSkipped  int                 `json:"filesSkipped"`
	Roots         []ModernizeRoot     `json:"roots"`
}

// ModernizeSummary contains rewrite counts.
type ModernizeSummary struct {
	StepsRewritten int `json:"stepsRewritten"`
	FilesRewritten int `json:"filesRewritten"`
	ManualSteps    int `json:"manualSteps"`
}

// ModernizeWarning is a modernize parser warning.
type ModernizeWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Message  string `json:"message"`
}

// ModernizeRoot is one modernize input root.
type ModernizeRoot struct {
	Path         string `json:"path"`
	FilesScanned int    `json:"filesScanned"`
	Findings     int    `json:"findings"`
	Pass         bool   `json:"pass"`
}

// Item is one validated result file.
type Item struct {
	Kind      string
	Path      string
	Convert   *convert.Report
	Modernize *ModernizeReport
}

// Decode validates one persisted result. The optional kind field is accepted
// for callers that wrap results; otherwise the unambiguous native shape wins.
func Decode(path string, data []byte) (Item, error) {
	if len(data) > MaxInputBytes {
		return Item{}, fmt.Errorf("%s: result exceeds %d bytes", path, MaxInputBytes)
	}
	var raw map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return Item{}, fmt.Errorf("%s: invalid JSON: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Item{}, fmt.Errorf("%s: trailing data after the result", path)
	}
	if raw == nil {
		return Item{}, fmt.Errorf("%s: result must be an object", path)
	}
	version, ok := raw["schemaVersion"]
	if !ok {
		return Item{}, fmt.Errorf("%s: missing schemaVersion", path)
	}
	var v int
	if err := json.Unmarshal(version, &v); err != nil || v != SchemaVersion {
		return Item{}, fmt.Errorf("%s: unsupported schemaVersion", path)
	}
	kind := ""
	if value, ok := raw["kind"]; ok {
		if err := json.Unmarshal(value, &kind); err != nil || (kind != "convert" && kind != "modernize") {
			return Item{}, fmt.Errorf("%s: unknown kind", path)
		}
		delete(raw, "kind")
	} else {
		_, convertShape := raw["files"]
		_, modernizeShape := raw["findings"]
		if convertShape == modernizeShape {
			return Item{}, fmt.Errorf("%s: unknown result kind", path)
		}
		if convertShape {
			kind = "convert"
		} else {
			kind = "modernize"
		}
	}
	clean, err := json.Marshal(raw)
	if err != nil {
		return Item{}, err
	}
	item := Item{Kind: kind, Path: path}
	if kind == "convert" {
		if err := requireFields(raw, "schemaVersion", "files", "diagnostics", "requiredSecrets", "dispositions", "totals"); err != nil {
			return Item{}, fmt.Errorf("%s: %w", path, err)
		}
		var value convert.Report
		if err := strictDecode(clean, &value); err != nil {
			return Item{}, fmt.Errorf("%s: invalid convert result: %w", path, err)
		}
		item.Convert = &value
	} else {
		if err := requireFields(raw, "schemaVersion", "diagnostics", "findings", "warnings", "filesScanned", "filesSkipped"); err != nil {
			return Item{}, fmt.Errorf("%s: %w", path, err)
		}
		var value ModernizeReport
		if err := strictDecode(clean, &value); err != nil {
			return Item{}, fmt.Errorf("%s: invalid modernize result: %w", path, err)
		}
		item.Modernize = &value
	}
	return item, nil
}

func requireFields(raw map[string]json.RawMessage, fields ...string) error {
	for _, field := range fields {
		if _, ok := raw[field]; !ok {
			return fmt.Errorf("missing %s", field)
		}
	}
	return nil
}

func strictDecode(data []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON data")
		}
		return err
	}
	return nil
}

// Document is the versioned rendered report envelope.
type Document struct {
	SchemaVersion int          `json:"schemaVersion"`
	Reports       []JSONReport `json:"reports"`
}

// JSONReport is one result in the rendered JSON envelope.
type JSONReport struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Result any    `json:"result"`
}

// JSON returns a schema-validated deterministic JSON envelope.
func JSON(items []Item, r *redact.Redactor) ([]byte, error) {
	if r == nil {
		r = redact.New()
	}
	doc := Document{SchemaVersion: SchemaVersion, Reports: make([]JSONReport, 0, len(items))}
	for _, item := range items {
		value := any(item.Convert)
		if item.Modernize != nil {
			value = item.Modernize
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		var generic any
		if err := json.Unmarshal(encoded, &generic); err != nil {
			return nil, err
		}
		doc.Reports = append(doc.Reports, JSONReport{Kind: item.Kind, Path: r.Redact(item.Path), Result: redactValue(generic, r)})
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := validateDocument(doc); err != nil {
		return nil, fmt.Errorf("validate rendered report: %w", err)
	}
	return out.Bytes(), nil
}

func validateDocument(doc Document) error {
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemas.ReportV1))
	if err != nil {
		return err
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	const schemaURL = "https://github.com/HarnageaGabriel/trasloco/schemas/report/report-v1.schema.json"
	if err := compiler.AddResource(schemaURL, parsed); err != nil {
		return err
	}
	sch, err := compiler.Compile(schemaURL)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return sch.Validate(instance)
}

// Markdown writes deterministic, escaped Markdown for validated results.
func Markdown(w io.Writer, items []Item, r *redact.Redactor) error {
	if r == nil {
		r = redact.New()
	}
	var b strings.Builder
	b.WriteString("# Trasloco report\n\n")
	for _, item := range items {
		fmt.Fprintf(&b, "## %s: %s\n\n", item.Kind, md(r.Redact(item.Path)))
		if item.Convert != nil {
			fmt.Fprintf(&b, "| Converted | Approximated | Manual |\n|---:|---:|---:|\n| %d | %d | %d |\n\n", item.Convert.Totals.Converted, item.Convert.Totals.Approximated, item.Convert.Totals.Manual)
			b.WriteString("| Input | Output | Status |\n|---|---|---|\n")
			for _, f := range item.Convert.Files {
				status := "ok"
				if f.Blocked || f.NoFile {
					status = "blocked"
				}
				fmt.Fprintf(&b, "| %s | %s | %s |\n", md(r.Redact(f.Input)), md(r.Redact(f.Output)), status)
			}
		} else {
			fmt.Fprintf(&b, "| Files scanned | Files skipped | Findings |\n|---:|---:|---:|\n| %d | %d | %d |\n\n", item.Modernize.FilesScanned, item.Modernize.FilesSkipped, len(item.Modernize.Findings))
			b.WriteString("| Path | Line | Task | Action |\n|---|---:|---|---|\n")
			for _, f := range item.Modernize.Findings {
				fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", md(r.Redact(f.Path)), f.Line, md(r.Redact(f.RetiredTask)), md(r.Redact(f.Action)))
			}
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func md(value string) string {
	var b strings.Builder
	for _, r := range value {
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteByte(' ')
			}
			continue
		}
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '|':
			b.WriteString("\\|")
		case '`':
			b.WriteString("\\`")
		case '[':
			b.WriteString("\\[")
		case ']':
			b.WriteString("\\]")
		case '(':
			b.WriteString("\\(")
		case ')':
			b.WriteString("\\)")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func redactValue(value any, r *redact.Redactor) any {
	switch v := value.(type) {
	case string:
		return r.Redact(v)
	case []any:
		for i := range v {
			v[i] = redactValue(v[i], r)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		//trasloco:unordered-ok keys are sorted immediately below
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			value := v[k]
			delete(v, k)
			v[r.Redact(k)] = redactValue(value, r)
		}
	}
	return value
}

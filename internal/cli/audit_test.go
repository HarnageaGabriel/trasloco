package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/redact"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestAuditReadiness(t *testing.T) {
	tests := []struct {
		name                                              string
		allEmitted                                        bool
		placeholders, approximated, retiredTasks, secrets int
		want                                              string
	}{
		{"ready", true, 0, 0, 0, 0, "ready"},
		{"review approximation", true, 0, 1, 0, 0, "needs-review"},
		{"review retired task", true, 0, 0, 1, 0, "needs-review"},
		{"blocked output", false, 0, 0, 0, 0, "blocked"},
		{"blocked placeholder", true, 1, 0, 0, 0, "blocked"},
		{"blocked secret", true, 0, 0, 0, 1, "blocked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := auditReadiness(tt.allEmitted, tt.placeholders, tt.approximated, tt.retiredTasks, tt.secrets); got != tt.want {
				t.Fatalf("readiness = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAuditJSONMatchesSchemaAndUsesArrays(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "audit-v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	const schemaURL = "https://github.com/HarnageaGabriel/trasloco/schemas/audit-v1.schema.json"
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource(schemaURL, doc); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(schemaURL)
	if err != nil {
		t.Fatal(err)
	}
	for _, files := range []map[string]string{nil, {"pipeline.yml": "steps: []\n"}} {
		t.Run(map[bool]string{true: "empty", false: "populated"}[len(files) == 0], func(t *testing.T) {
			root := t.TempDir()
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var out, errOut bytes.Buffer
			a := &app{io: IO{Out: &out, Err: &errOut, Redactor: redact.New()}, output: OutputJSON}
			if err := runAudit(context.Background(), a, root); err != nil {
				t.Fatalf("runAudit: %v", err)
			}
			instance, err := jsonschema.UnmarshalJSON(strings.NewReader(out.String()))
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(instance); err != nil {
				t.Fatalf("audit output does not validate: %v\n%s", err, out.String())
			}
			var report struct {
				Files  []any `json:"files"`
				Totals struct {
					RequiredSecrets []string `json:"requiredSecrets"`
				} `json:"totals"`
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Files == nil || report.Totals.RequiredSecrets == nil {
				t.Fatal("audit arrays must not be null")
			}
		})
	}
}

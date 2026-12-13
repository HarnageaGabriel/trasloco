package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var update = flag.Bool("update", false, "update the modernize report golden files")

// TestModernizeReportGoldens pins the text, JSON and SARIF reports of the
// fixed fixture and proves they are deterministic across two runs.
// Regenerate the golden files with:
//
//	go test ./internal/cli -run TestModernizeReportGoldens -update
func TestModernizeReportGoldens(t *testing.T) {
	path := "testdata/modernize/pipeline.yml"
	for _, format := range []string{"text", "json", "sarif"} {
		t.Run(format, func(t *testing.T) {
			code, first, stderr := executeModernize(t, "modernize", "--format", format, path)
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit = %d, stderr = %s", code, stderr)
			}
			code, second, stderr := executeModernize(t, "modernize", "--format", format, path)
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit = %d, stderr = %s", code, stderr)
			}
			if first != second {
				t.Fatal("report changed between identical runs")
			}
			golden := filepath.Join("testdata", "modernize", "golden", format+".golden")
			if *update {
				if err := os.MkdirAll(filepath.Dir(golden), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(first), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(string(want), first); diff != "" {
				t.Errorf("golden report (-want +got):\n%s", diff)
			}
		})
	}
}

const modernizeSchemaURL = "https://github.com/HarnageaGabriel/trasloco/schemas/report/modernize-v1.schema.json"

func modernizeReportSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "report", "modernize-v1.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource(modernizeSchemaURL, doc); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(modernizeSchemaURL)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func validateModernizeJSON(t *testing.T, schema *jsonschema.Schema, output string) {
	t.Helper()
	instance, err := jsonschema.UnmarshalJSON(strings.NewReader(output))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(instance); err != nil {
		t.Fatalf("report does not validate against the modernize v1 schema: %v", err)
	}
}

// TestModernizeJSONReportSchema validates real --format json output against
// schemas/report/modernize-v1.schema.json, with and without the --write
// summary, and proves the schema rejects a wrong schemaVersion.
func TestModernizeJSONReportSchema(t *testing.T) {
	schema := modernizeReportSchema(t)
	path := "testdata/modernize/pipeline.yml"
	code, output, stderr := executeModernize(t, "modernize", "--format", "json", path)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	validateModernizeJSON(t, schema, output)

	root := writeTree(t, map[string]string{"pipeline.yml": retiredCopy})
	code, output, stderr = executeModernize(t, "modernize", "--write", "--format", "json", root)
	if code != ExitOK || stderr != "" {
		t.Fatalf("write exit = %d, stderr = %s", code, stderr)
	}
	validateModernizeJSON(t, schema, output)

	var report map[string]any
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	report["schemaVersion"] = 2
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(instance); err == nil {
		t.Fatal("schema accepted schemaVersion 2")
	}
}

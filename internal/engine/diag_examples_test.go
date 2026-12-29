package engine

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/vars"
	"github.com/HarnageaGabriel/trasloco/internal/selector"
)

var updateDiagExamples = flag.Bool("update", false, "rewrite registry examples from generated converter output")

func TestDiagnosticRegistryExamples(t *testing.T) {
	updates := map[string]string{}
	// Same actions lock as "trasloco convert", so examples match its output.
	cat, err := catalog.Load(context.Background(), catalogdata.FS, diag.NewCollector())
	if err != nil {
		t.Fatal(err)
	}
	options := ConvertOptions{Actions: catalog.ActionsLock{Actions: cat.Actions}}
	for _, entry := range diag.List() {
		if entry.Example == nil {
			continue
		}
		t.Run(entry.Code, func(t *testing.T) {
			if entry.Area == "VAR" {
				output := variableExample(t, entry.Code, entry.Example.ADO)
				if *updateDiagExamples {
					block, err := json.Marshal(map[string]string{"ado": entry.Example.ADO, "github": "", "output": output})
					if err != nil {
						t.Fatal(err)
					}
					updates[entry.Code] = string(block)
				} else if entry.Example.Output != output {
					t.Errorf("example.output differs from variable evaluator")
				}
				return
			}
			if entry.Area == "SEL" {
				output := selectorExample(t, entry.Code, entry.Example.ADO)
				if *updateDiagExamples {
					block, err := json.Marshal(map[string]string{"ado": entry.Example.ADO, "github": "", "output": output})
					if err != nil {
						t.Fatal(err)
					}
					updates[entry.Code] = string(block)
					return
				}
				if entry.Example.Output != output {
					t.Errorf("example.output differs from selector diagnostic")
				}
				return
			}
			if entry.Area == "MOD" {
				github, diagnostics, _, err := modernize.Rewrite(context.Background(), []byte(entry.Example.ADO), "azure-pipelines.yml", cat)
				if err != nil {
					t.Fatal(err)
				}
				var finding any
				reportFinding := false
				for _, candidate := range diagnostics {
					if candidate.Code == entry.Code {
						finding = candidate
						break
					}
				}
				if finding == nil {
					findings, _ := modernize.Scan("azure-pipelines.yml", []byte(entry.Example.ADO), cat)
					for _, candidate := range findings {
						if candidate.Code == entry.Code {
							finding = candidate
							reportFinding = true
							break
						}
					}
				}
				if finding == nil {
					t.Fatalf("modernize did not produce %s", entry.Code)
				}
				output, err := json.MarshalIndent(finding, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				output = append(output, '\n')
				if *updateDiagExamples {
					block, err := json.Marshal(struct {
						ADO           string `json:"ado"`
						GitHub        string `json:"github"`
						Output        string `json:"output"`
						ReportFinding bool   `json:"reportFinding,omitempty"`
					}{entry.Example.ADO, string(github), string(output), reportFinding})
					if err != nil {
						t.Fatal(err)
					}
					updates[entry.Code] = string(block)
					return
				}
				if string(github) != entry.Example.GitHub {
					t.Errorf("example.github differs from generated modernization output")
				}
				if string(output) != entry.Example.Output {
					t.Errorf("example.output differs from generated modernization finding")
				}
				return
			}
			result, err := Convert(context.Background(), "azure-pipelines.yml", []byte(entry.Example.ADO), options)
			if err != nil {
				t.Fatal(err)
			}
			var finding diag.Diagnostic
			for _, file := range result.Report.Files {
				for _, candidate := range file.Diagnostics {
					if candidate.Code == entry.Code {
						finding = candidate
						break
					}
				}
			}
			if finding.Code == "" {
				t.Fatalf("conversion did not produce %s", entry.Code)
			}
			output, err := json.MarshalIndent(finding, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			output = append(output, '\n')
			github := []byte(nil)
			if result.File != nil {
				github = result.File.Data
			}
			if len(strings.Split(strings.TrimSuffix(string(github), "\n"), "\n")) > 30 {
				t.Fatalf("generated workflow has %d lines; short examples must be at most 30", len(strings.Split(strings.TrimSuffix(string(github), "\n"), "\n")))
			}
			if *updateDiagExamples {
				block, err := json.Marshal(map[string]string{"ado": entry.Example.ADO, "github": string(github), "output": string(output)})
				if err != nil {
					t.Fatal(err)
				}
				updates[entry.Code] = string(block)
				return
			}
			if entry.Example.GitHub != "" && !strings.HasSuffix(entry.Example.GitHub, "\n") {
				t.Errorf("example.github must end with LF")
			}
			if string(github) != entry.Example.GitHub {
				t.Errorf("example.github differs from generated workflow")
			}
			if string(output) != entry.Example.Output {
				t.Errorf("example.output differs from generated diagnostic")
			}
		})
	}
	if *updateDiagExamples {
		if err := rewriteRegistryExamples(updates); err != nil {
			t.Fatal(err)
		}
	}
}

func variableExample(t *testing.T, code, input string) string {
	t.Helper()
	collector := diag.NewCollector()
	pipeline := parse.Source("azure-pipelines.yml", []byte(input), collector)
	context := vars.Context{}
	switch code {
	case "TRL-VAR-0004":
		context.Groups = []vars.VariableGroup{{Name: "first", Authorized: true, Plain: []vars.PlainVariable{{Name: "x", Value: "one"}}}, {Name: "second", Authorized: true, Plain: []vars.PlainVariable{{Name: "x", Value: "two"}}}}
	case "TRL-VAR-0006":
		// Missing group is produced by the evaluator when no matching context is supplied.
	case "TRL-VAR-0010":
		context.LimitQueueTimeVariables = true
		context.Queue = []vars.QueueAssignment{{Name: "x", Value: "queued"}}
	case "TRL-VAR-0011":
		context.Groups = []vars.VariableGroup{{Name: "secure", Authorized: false}}
	case "TRL-VAR-0016":
		context.AgentOS = vars.AgentOSLinux
	}
	_, err := vars.Evaluate(pipeline, context, collector)
	if err != nil && code != "TRL-VAR-0009" && code != "TRL-VAR-0010" && code != "TRL-VAR-0011" && code != "TRL-VAR-0014" {
		t.Fatal(err)
	}
	for _, finding := range collector.List() {
		if finding.Code == code {
			return marshalDiagnostic(t, finding)
		}
	}
	t.Fatalf("variable evaluator did not produce %s", code)
	return ""
}

func selectorExample(t *testing.T, code, input string) string {
	t.Helper()
	if code == "TRL-SEL-0007" {
		_, err := selector.Resolve(nil, []string{input}, nil)
		return selectorErrorOutput(t, err)
	}
	inventory := []selector.Repository(nil)
	var endpoints []selector.Endpoint
	switch code {
	case "TRL-SEL-0005":
		inventory = []selector.Repository{{Platform: "github", Organization: "Acme", Name: "API", ID: "repo", Pipelines: []selector.Pipeline{{ID: "build", Name: "Build"}}}}
	case "TRL-SEL-0006":
		inventory = []selector.Repository{{Platform: "github", Organization: "Acme", Name: "API", ID: "repo", Pipelines: []selector.Pipeline{{ID: "one", Name: "Build"}, {ID: "two", Name: "Build"}}}}
	case "TRL-SEL-0008":
		endpoints = []selector.Endpoint{{Platform: "github", URL: "https://github.com", Organization: "Acme"}}
	}
	result, err := selector.Resolve([]string{input}, nil, inventory, endpoints...)
	if err != nil {
		return selectorErrorOutput(t, err)
	}
	for _, finding := range result.Diagnostics {
		if finding.Code == code {
			return marshalDiagnostic(t, finding)
		}
	}
	t.Fatalf("selector did not produce %s", code)
	return ""
}

func selectorErrorOutput(t *testing.T, err error) string {
	t.Helper()
	var finding *diag.Error
	if !errors.As(err, &finding) {
		t.Fatalf("selector returned %T %v", err, err)
	}
	return marshalDiagnostic(t, finding.Finding)
}

func marshalDiagnostic(t *testing.T, finding diag.Diagnostic) string {
	t.Helper()
	output, err := json.MarshalIndent(finding, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(append(output, '\n'))
}

func rewriteRegistryExamples(updates map[string]string) error {
	path := "../diag/registry.yaml"
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	for code, example := range updates {
		for i, line := range lines {
			if strings.Contains(line, `"code":`) && strings.Contains(line, `"`+code+`"`) {
				if exampleIndex := strings.Index(line, `"example":`); exampleIndex >= 0 {
					lines[i] = line[:exampleIndex] + `"example":  ` + example + "\n"
					break
				}
				for j := i + 1; j < len(lines) && !strings.Contains(lines[j], `"code":`); j++ {
					if strings.Contains(lines[j], `"example":`) {
						lines[j] = `                      "example":  ` + example + "\n"
						break
					}
				}
				break
			}
		}
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600)
}

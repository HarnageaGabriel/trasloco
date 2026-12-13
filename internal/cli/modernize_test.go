package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func executeModernize(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, IO{Out: &out, Err: &errOut, Getenv: func(string) (string, bool) { return "", false }})
	return code, out.String(), errOut.String()
}

func TestModernizeExitCodesAndDeterminism(t *testing.T) {
	path := "testdata/modernize/pipeline.yml"
	code, first, stderr := executeModernize(t, "modernize", path)
	if code != ExitOK {
		t.Fatalf("default exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(first, "COPYFILES@1") || !strings.Contains(first, "-> CopyFiles@2  [drop-in replacement]") {
		t.Fatalf("text output = %s", first)
	}
	code, second, stderr := executeModernize(t, "modernize", "--check", path)
	if code != ExitPolicy {
		t.Fatalf("--check exit = %d, stderr = %s", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("--check stderr = %q", stderr)
	}
	if first != second {
		t.Fatal("report changed between identical runs")
	}
}

func TestModernizeJSONAndSARIFShape(t *testing.T) {
	path := "testdata/modernize/pipeline.yml"
	code, output, stderr := executeModernize(t, "modernize", "--format", "json", path)
	if code != ExitOK {
		t.Fatalf("json exit = %d, stderr = %s", code, stderr)
	}
	var report struct {
		SchemaVersion int              `json:"schemaVersion"`
		Findings      []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d", report.SchemaVersion)
	}
	if !strings.Contains(output, `"schemaVersion": 1`) || strings.Index(output, `"schemaVersion"`) > strings.Index(output, `"findings"`) {
		t.Fatalf("schemaVersion must be the first key: %s", output)
	}
	if len(report.Findings) != 5 {
		t.Fatalf("findings = %d", len(report.Findings))
	}

	code, output, stderr = executeModernize(t, "modernize", "--format", "sarif", path)
	if code != ExitOK {
		t.Fatalf("sarif exit = %d, stderr = %s", code, stderr)
	}
	var sarif struct {
		Version string `json:"version"`
		Runs    []struct {
			Tool struct {
				Driver struct {
					Name  string `json:"name"`
					Rules []struct {
						ID string `json:"id"`
					} `json:"rules"`
				} `json:"driver"`
			} `json:"tool"`
			Results []struct {
				RuleID    string `json:"ruleId"`
				Locations []struct {
					PhysicalLocation struct {
						ArtifactLocation struct {
							URI string `json:"uri"`
						} `json:"artifactLocation"`
						Region struct {
							StartLine   int `json:"startLine"`
							StartColumn int `json:"startColumn"`
						} `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(output), &sarif); err != nil {
		t.Fatal(err)
	}
	if sarif.Version != "2.1.0" || len(sarif.Runs) != 1 || len(sarif.Runs[0].Results) != 5 || len(sarif.Runs[0].Tool.Driver.Rules) != 6 || sarif.Runs[0].Tool.Driver.Name == "" {
		t.Fatalf("invalid SARIF shape: %#v", sarif)
	}
	for _, result := range sarif.Runs[0].Results {
		if result.RuleID == "" || len(result.Locations) != 1 || result.Locations[0].PhysicalLocation.ArtifactLocation.URI == "" || result.Locations[0].PhysicalLocation.Region.StartLine == 0 || result.Locations[0].PhysicalLocation.Region.StartColumn == 0 {
			t.Fatalf("invalid SARIF result: %#v", result)
		}
	}
}

func TestModernizeJSONSummaryOnlyOnWrite(t *testing.T) {
	root := writeTree(t, map[string]string{"pipeline.yml": retiredCopy})
	code, output, stderr := executeModernize(t, "modernize", "--write", "--format", "json", root)
	if code != ExitOK || stderr != "" {
		t.Fatalf("write exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(output, `"summary":`) || !strings.Contains(output, `"summaryText":`) {
		t.Fatalf("write report must include summary and summaryText: %s", output)
	}
	root = writeTree(t, map[string]string{"pipeline.yml": retiredCopy})
	code, output, stderr = executeModernize(t, "modernize", "--check", "--format", "json", root)
	if code != ExitPolicy || stderr != "" {
		t.Fatalf("check exit = %d, stderr = %s", code, stderr)
	}
	if strings.Contains(output, `"summary":`) || strings.Contains(output, `"summaryText":`) {
		t.Fatalf("check report must omit summary and summaryText: %s", output)
	}
}

func TestModernizeContinuesAfterNonPipelineYAML(t *testing.T) {
	code, output, stderr := executeModernize(t, "modernize", "testdata/modernize")
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(output, "AppCenterDistribute@2") || stderr != "" || strings.Contains(output, "not-pipeline") {
		t.Fatalf("stdout=%s\nstderr=%s", output, stderr)
	}
}

func TestModernizeGroupsRootsForMultiPath(t *testing.T) {
	clean := writeTree(t, map[string]string{"pipeline.yml": "steps:\n- script: echo ok\n"})
	retired := writeTree(t, map[string]string{"pipeline.yml": retiredCopy})

	code, output, stderr := executeModernize(t, "modernize", "--format", "json", clean, retired)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var report struct {
		Roots []struct {
			Path         string `json:"path"`
			FilesScanned int    `json:"filesScanned"`
			Findings     int    `json:"findings"`
			Pass         bool   `json:"pass"`
		} `json:"roots"`
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 2 {
		t.Fatalf("roots = %d, want 2: %s", len(report.Roots), output)
	}
	if report.Roots[0].FilesScanned != 1 || report.Roots[0].Findings != 0 || !report.Roots[0].Pass {
		t.Fatalf("clean root = %#v", report.Roots[0])
	}
	if report.Roots[1].FilesScanned != 1 || report.Roots[1].Findings != 1 || report.Roots[1].Pass {
		t.Fatalf("retired root = %#v", report.Roots[1])
	}

	code, output, stderr = executeModernize(t, "modernize", clean, retired)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(output, "Roots:") || !strings.Contains(output, "[pass]") || !strings.Contains(output, "[fail]") {
		t.Fatalf("multi-root text summary = %s", output)
	}

	code, output, stderr = executeModernize(t, "modernize", retired)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if strings.Contains(output, "Roots:") {
		t.Fatalf("single root must omit per-root section: %s", output)
	}
}

func TestModernizeRootFailsWhenInputNotFullyScanned(t *testing.T) {
	broken := writeTree(t, map[string]string{"azure-pipelines.yml": "steps:\n\t- task: Bash@3\n"})
	code, output, stderr := executeModernize(t, "modernize", "--format", "json", broken)
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var report struct {
		Roots []struct {
			FilesScanned int  `json:"filesScanned"`
			Findings     int  `json:"findings"`
			Pass         bool `json:"pass"`
		} `json:"roots"`
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 1 {
		t.Fatalf("roots = %d, want 1: %s", len(report.Roots), output)
	}
	if report.Roots[0].Pass || report.Roots[0].FilesScanned != 1 || report.Roots[0].Findings != 0 {
		t.Fatalf("parse-error root must not pass: %#v", report.Roots[0])
	}
}

func TestModernizeNestedRootsDeduplicateFile(t *testing.T) {
	root := writeTree(t, map[string]string{"sub/azure-pipelines.yml": retiredCopy})
	sub := filepath.Join(root, "sub")

	code, output, stderr := executeModernize(t, "modernize", "--format", "json", root, sub)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var report struct {
		FilesScanned int `json:"filesScanned"`
		Findings     []struct {
			Path string `json:"path"`
		} `json:"findings"`
		Roots []struct {
			FilesScanned int  `json:"filesScanned"`
			Findings     int  `json:"findings"`
			Pass         bool `json:"pass"`
		} `json:"roots"`
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if report.FilesScanned != 1 || len(report.Findings) != 1 {
		t.Fatalf("aggregate must stay deduplicated: %s", output)
	}
	if len(report.Roots) != 2 {
		t.Fatalf("roots = %d, want 2: %s", len(report.Roots), output)
	}
	for _, root := range report.Roots {
		if root.FilesScanned != 1 || root.Findings != 1 || root.Pass {
			t.Fatalf("each containing root must count the file: %#v", root)
		}
	}
}

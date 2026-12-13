package engine

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	goyaml "go.yaml.in/yaml/v3"

	shippedcatalog "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/actionlint"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/convert"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit"
)

const corpus = "../../testdata/azurepipelines/corpus/"

func run(t *testing.T, path string, data []byte) (ConvertResult, []byte) {
	t.Helper()
	result, err := Convert(context.Background(), path, data, ConvertOptions{})
	if err != nil {
		t.Fatalf("Convert(%s): %v", path, err)
	}
	encoded, err := convert.Encode(result.Report)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return result, encoded
}

func TestConvertCorpusEndToEnd(t *testing.T) {
	for _, name := range []string{"caching/cache-npm.yml", "artifacts/publish-shorthand.yml", "checkout/checkout-lfs.yml"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.FromSlash(corpus + name))
			if err != nil {
				t.Fatal(err)
			}
			first, firstReport := run(t, name, data)
			if first.File == nil || len(first.File.Data) == 0 {
				t.Fatalf("no file emitted; report: %s", firstReport)
			}
			if len(first.Report.Files) != 1 || first.Report.Files[0].Input != name {
				t.Fatalf("report files = %+v", first.Report.Files)
			}
			second, secondReport := run(t, name, data)
			if !bytes.Equal(first.File.Data, second.File.Data) || first.File.Path != second.File.Path {
				t.Fatal("emitted file is not deterministic")
			}
			if !bytes.Equal(firstReport, secondReport) {
				t.Fatal("report is not deterministic")
			}
		})
	}
}

func TestConvertParseErrorYieldsReportWithoutFile(t *testing.T) {
	result, encoded := run(t, "bad.yml", []byte("steps:\n  - script: [unterminated\n"))
	if result.File != nil {
		t.Fatalf("file emitted for a parse error: %s", result.File.Path)
	}
	found := false
	for _, d := range result.Report.Diagnostics {
		if d.Severity == diag.SeverityError {
			found = true
		}
	}
	if !found {
		t.Fatalf("no error diagnostic in report: %s", encoded)
	}
}

func TestConvertSecretValueNeverEscapes(t *testing.T) {
	const secret = "s3cr3t-value-9f2a"
	src := "variables:\n  - name: dbPassword\n    value: " + secret + "\nsteps:\n  - script: echo hi\n"
	result, encoded := run(t, "azure-pipelines.yml", []byte(src))
	if strings.Contains(string(encoded), secret) {
		t.Fatal("secret reached the report")
	}
	if result.File != nil && strings.Contains(string(result.File.Data), secret) {
		t.Fatal("secret reached the emitted file")
	}
}

// shippedLock loads the repository action lock the emitted checkout pins to.
func shippedLock(t *testing.T) catalog.ActionsLock {
	t.Helper()
	data, err := fs.ReadFile(shippedcatalog.FS, "github-actions/actions.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var lock catalog.ActionsLock
	if err := goyaml.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

// TestConvertCheckoutPipelineEndToEnd converts a small pipeline with no run
// steps through the registered mappers: bytes in, workflow YAML plus report
// out, deterministic across two runs, actionlint-clean, and the normalize
// synthesis diagnostic reaches the report.
func TestConvertCheckoutPipelineEndToEnd(t *testing.T) {
	src := []byte("pool:\n  vmImage: ubuntu-22.04\nsteps:\n  - checkout: self\n    fetchDepth: 1\n")
	options := ConvertOptions{
		Actions:        shippedLock(t),
		RepositoryType: normalize.RepositoryGitHub,
	}
	first, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if first.File == nil || len(first.File.Data) == 0 {
		t.Fatalf("no file emitted; report: %+v", first.Report)
	}
	if !strings.Contains(string(first.File.Data), "uses: actions/checkout@") {
		t.Fatalf("the registered checkout mapper did not run:\n%s", first.File.Data)
	}
	findings, err := actionlint.Validate(context.Background(), first.File.Path, first.File.Data)
	if err != nil {
		t.Fatalf("actionlint: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("actionlint findings: %+v\n%s", findings, first.File.Data)
	}
	if len(first.Report.Files) != 1 || first.Report.Files[0].Input != "azure-pipelines.yml" ||
		first.Report.Files[0].Output != first.File.Path || first.Report.Files[0].SHA256 == "" {
		t.Fatalf("report file entry = %+v", first.Report.Files)
	}
	synthesized := false
	for _, d := range first.Report.Files[0].Diagnostics {
		if d.Code == "TRL-CONV-0004" {
			synthesized = true
		}
	}
	if !synthesized {
		t.Fatal("the normalize synthesis diagnostic did not reach the report")
	}
	second, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert (second run): %v", err)
	}
	if second.File == nil || !bytes.Equal(first.File.Data, second.File.Data) || first.File.Path != second.File.Path {
		t.Fatal("emitted file is not deterministic")
	}
	firstReport, err := convert.Encode(first.Report)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	secondReport, err := convert.Encode(second.Report)
	if err != nil {
		t.Fatalf("Encode (second run): %v", err)
	}
	if !bytes.Equal(firstReport, secondReport) {
		t.Fatal("report is not deterministic")
	}
}

// TestConvertRunStepSecretEnvEndToEnd converts a script step whose env
// references a declared secret macro through the registered mappers: the env
// entry renders the GitHub secret reference, the secret value never reaches
// the file, and actionlint accepts the workflow.
func TestConvertRunStepSecretEnvEndToEnd(t *testing.T) {
	const secret = "hunter2-Azure-secret-value"
	src := []byte("pool:\n  vmImage: ubuntu-22.04\nvariables:\n  - name: TOKEN\n    value: " + secret +
		"\nsteps:\n  - script: echo hello\n    env:\n      TOKEN: $(TOKEN)\n")
	options := ConvertOptions{RepositoryType: normalize.RepositoryGitHub}
	result, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.File == nil || len(result.File.Data) == 0 {
		t.Fatalf("no file emitted; report: %+v", result.Report)
	}
	if !strings.Contains(string(result.File.Data), "${{ secrets.TOKEN }}") {
		t.Fatalf("the registered steps mapper did not render the secret reference:\n%s", result.File.Data)
	}
	if strings.Contains(string(result.File.Data), secret) {
		t.Fatal("secret value reached the emitted file")
	}
	findings, err := actionlint.Validate(context.Background(), result.File.Path, result.File.Data)
	if err != nil {
		t.Fatalf("actionlint: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("actionlint findings: %+v\n%s", findings, result.File.Data)
	}
}

// TestConvertConditionsEndToEnd converts step conditions through the
// registered mappers (E10): a translatable condition renders its GitHub `if`,
// and an untranslatable one becomes a loud placeholder whose diagnostic
// reaches the report.
func TestConvertConditionsEndToEnd(t *testing.T) {
	options := ConvertOptions{RepositoryType: normalize.RepositoryGitHub}
	src := []byte("pool:\n  vmImage: ubuntu-22.04\nsteps:\n" +
		"  - script: echo a\n    condition: always()\n" +
		"  - script: echo b\n    condition: failed()\n")
	result, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.File == nil || len(result.File.Data) == 0 {
		t.Fatalf("no file emitted; report: %+v", result.Report)
	}
	for _, want := range []string{"${{ always() }}", "${{ failure() }}"} {
		if !strings.Contains(string(result.File.Data), want) {
			t.Fatalf("emitted workflow lacks %q:\n%s", want, result.File.Data)
		}
	}

	bad := []byte("pool:\n  vmImage: ubuntu-22.04\nvariables:\n  count: \"1\"\nsteps:\n" +
		"  - script: echo a\n    condition: and(succeeded(), lt(variables.count, 3))\n")
	badResult, err := Convert(context.Background(), "azure-pipelines.yml", bad, options)
	if err != nil {
		t.Fatalf("Convert (untranslatable): %v", err)
	}
	if badResult.File == nil || !strings.Contains(string(badResult.File.Data), "TRL-EXPR-0002") {
		t.Fatalf("untranslatable condition did not become a placeholder:\n%s", badResult.File.Data)
	}
	found := false
	for _, d := range badResult.Report.Files[0].Diagnostics {
		if d.Code == "TRL-EXPR-0002" {
			found = true
		}
	}
	if !found {
		t.Fatalf("TRL-EXPR-0002 did not reach the report: %+v", badResult.Report.Files[0].Diagnostics)
	}
}

// TestConvertJobConditionPlaceholderEndToEnd checks emit-gha.md 5.4 rule 5:
// a job condition outside the verified subset makes the affected job itself
// the section 2.5 job placeholder, with the condition diagnostic on the job,
// instead of leaving the job rendered and placeholdering every step.
func TestConvertJobConditionPlaceholderEndToEnd(t *testing.T) {
	src := []byte("pool:\n  vmImage: ubuntu-22.04\nvariables:\n  mode: fast\njobs:\n" +
		"  - job: build\n    condition: eq(variables.mode, 'fast')\n    steps:\n" +
		"      - script: echo first\n      - script: echo second\n")
	options := ConvertOptions{RepositoryType: normalize.RepositoryGitHub}
	result, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.File == nil || len(result.File.Data) == 0 {
		t.Fatalf("no file emitted; report: %+v", result.Report)
	}
	data := string(result.File.Data)
	if got := strings.Count(data, "Manual conversion required"); got != 1 {
		t.Fatalf("job placeholder steps = %d, want 1:\n%s", got, data)
	}
	for _, source := range []string{"echo first", "echo second"} {
		if strings.Contains(data, source) {
			t.Errorf("job placeholder rendered source text %q:\n%s", source, data)
		}
	}
	if strings.Contains(data, "if:") {
		t.Errorf("job placeholder kept a condition:\n%s", data)
	}
	found := false
	for _, d := range result.Report.Files[0].Diagnostics {
		if d.Code == "TRL-EXPR-0002" && d.Resource != nil && d.Resource.Key == "job:build" {
			found = true
		}
	}
	if !found {
		t.Fatalf("TRL-EXPR-0002 is not attached to job:build: %+v", result.Report.Files[0].Diagnostics)
	}
	findings, err := actionlint.Validate(context.Background(), result.File.Path, result.File.Data)
	if err != nil {
		t.Fatalf("actionlint: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("actionlint findings: %+v\n%s", findings, data)
	}
}

// TestConvertResolveDiagnosticReachesReport checks a resolve-stage failure:
// the missing template is an error diagnostic in the report and no file is
// emitted.
func TestConvertResolveDiagnosticReachesReport(t *testing.T) {
	result, encoded := run(t, "azure-pipelines.yml", []byte("steps:\n  - template: missing.yml\n"))
	if result.File != nil {
		t.Fatalf("file emitted despite a missing template: %s", result.File.Path)
	}
	found := false
	for _, d := range result.Report.Files[0].Diagnostics {
		if d.Code == "TRL-TPL-0001" && d.Severity == diag.SeverityError {
			found = true
		}
	}
	if !found {
		t.Fatalf("no TRL-TPL-0001 error in report: %s", encoded)
	}
}

// chainTemplates serves a fixed set of repository-relative template files.
type chainTemplates map[string]string

func (m chainTemplates) Open(_ context.Context, _, name string) ([]byte, diag.Source, error) {
	content, ok := m[name]
	if !ok {
		return nil, diag.Source{}, fmt.Errorf("template %q not found", name)
	}
	return []byte(content), diag.Source{File: name}, nil
}

// TestConvertExpansionLimitYieldsReportWithoutFile checks that the resolver
// expansion budget is an ordinary input problem: Convert returns a report
// carrying TRL-TPL-0003 and no file instead of a hard error.
func TestConvertExpansionLimitYieldsReportWithoutFile(t *testing.T) {
	templates := chainTemplates{}
	for i := 1; i <= 101; i++ {
		next := fmt.Sprintf("steps:\n- template: t%d.yml\n", i+1)
		if i == 101 {
			next = "steps:\n- script: leaf\n"
		}
		templates[fmt.Sprintf("t%d.yml", i)] = next
	}
	result, err := Convert(context.Background(), "azure-pipelines.yml", []byte("steps:\n- template: t1.yml\n"), ConvertOptions{Templates: templates})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.File != nil {
		t.Fatalf("file emitted despite the expansion limit: %s", result.File.Path)
	}
	if len(result.Report.Files) != 1 {
		t.Fatalf("report files = %+v", result.Report.Files)
	}
	found := false
	for _, d := range result.Report.Files[0].Diagnostics {
		if d.Code == "TRL-TPL-0003" && d.Severity == diag.SeverityError {
			found = true
		}
	}
	if !found {
		t.Fatal("no TRL-TPL-0003 error in report")
	}
}

// TestConvertStrictFlagReflectsSuppression checks the report's strict flag:
// it is set only when --strict actually suppressed the file, and stays false
// when the file was emitted.
func TestConvertStrictFlagReflectsSuppression(t *testing.T) {
	src := []byte("pool:\n  vmImage: ubuntu-22.04\nsteps:\n  - checkout: self\n")
	options := ConvertOptions{
		RepositoryType: normalize.RepositoryGitHub,
		Emit:           emit.Options{Strict: true},
	}
	result, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.File != nil {
		t.Fatalf("strict mode emitted a file despite an error diagnostic: %s", result.File.Path)
	}
	if len(result.Report.Files) != 1 || !result.Report.Files[0].Strict || !result.Report.Files[0].NoFile {
		t.Fatalf("report file entry = %+v, want strict suppression", result.Report.Files)
	}
	options.Emit.Strict = false
	loose, err := Convert(context.Background(), "azure-pipelines.yml", src, options)
	if err != nil {
		t.Fatalf("Convert (non-strict): %v", err)
	}
	if loose.File == nil {
		t.Fatal("non-strict conversion emitted no file")
	}
	if loose.Report.Files[0].Strict {
		t.Fatal("strict flag set although a file was emitted")
	}
}

// TestConvertAllowFailureApproximationReachesReport converts a job with
// continueOnError through the registered mappers and checks the step-option
// concern's allowFailure approximation reaches the report for that job.
func TestConvertAllowFailureApproximationReachesReport(t *testing.T) {
	src := []byte("jobs:\n- job: build\n  pool:\n    vmImage: ubuntu-22.04\n  continueOnError: true\n  steps:\n  - script: echo hi\n")
	result, err := Convert(context.Background(), "azure-pipelines.yml", src, ConvertOptions{RepositoryType: normalize.RepositoryGitHub})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.File == nil || len(result.File.Data) == 0 {
		t.Fatalf("no file emitted; report: %+v", result.Report)
	}
	if !strings.Contains(string(result.File.Data), "continue-on-error: true") {
		t.Fatalf("job allowFailure did not render continue-on-error:\n%s", result.File.Data)
	}
	for _, d := range result.Report.Files[0].Diagnostics {
		if d.Code == "TRL-CONV-0001" && d.Resource != nil && d.Resource.Key == "job:build" {
			return
		}
	}
	t.Fatalf("no TRL-CONV-0001 for job:build in report: %+v", result.Report.Files[0].Diagnostics)
}

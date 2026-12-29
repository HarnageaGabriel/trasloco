package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/convert"
)

const convertCheckoutSource = "pool:\n  vmImage: ubuntu-22.04\nsteps:\n  - checkout: self\n    fetchDepth: 1\n"

// convertFixture writes one input pipeline, changes into its directory and
// returns the repository-relative input path and a fresh output directory.
func convertFixture(t *testing.T, source string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "azure-pipelines.yml"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return "azure-pipelines.yml", filepath.Join(dir, "out")
}

func execConvert(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, IO{
		Out: &out, Err: &errOut, Getenv: func(string) (string, bool) { return "", false },
	})
	return code, out.String(), errOut.String()
}

func decodeConvertReport(t *testing.T, data string) convert.Report {
	t.Helper()
	var report convert.Report
	if err := json.Unmarshal([]byte(data), &report); err != nil {
		t.Fatalf("stdout is not a JSON report: %v\n%s", err, data)
	}
	return report
}

func readConvertReportFile(t *testing.T, outDir string) convert.Report {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(outDir, convertReportName))
	if err != nil {
		t.Fatal(err)
	}
	return decodeConvertReport(t, string(data))
}

func TestConvertEndToEnd(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	code, out, errOut := execConvert(t, "convert", path, "--out", outDir)
	if code != ExitOK {
		t.Fatalf("exit = %d, want 0; stderr: %s", code, errOut)
	}
	report := readConvertReportFile(t, outDir)
	if report.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d, want 1", report.SchemaVersion)
	}
	if len(report.Files) != 1 || report.Files[0].Input != "azure-pipelines.yml" || report.Files[0].NoFile {
		t.Fatalf("report files = %+v", report.Files)
	}
	workflow := filepath.Join(outDir, filepath.FromSlash(report.Files[0].Output))
	data, err := os.ReadFile(workflow)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != report.Files[0].SHA256 {
		t.Fatal("workflow bytes do not match the report sha256")
	}
	if !strings.Contains(out, "coverage:") || !strings.Contains(out, "placeholder") || strings.Contains(out, "TRL-") {
		t.Fatalf("stdout must carry the summary, not diagnostics:\n%s", out)
	}
	if !strings.Contains(errOut, "TRL-") {
		t.Fatalf("stderr must carry the diagnostics:\n%s", errOut)
	}
}

func TestConvertSummaryReportsFidelityAndDispositionKinds(t *testing.T) {
	var out bytes.Buffer
	report := convert.Report{
		Totals: convert.Totals{Converted: 4, Approximated: 2, Manual: 3},
		Dispositions: []convert.DispositionSummary{
			{Kind: "carried", Count: 1},
			{Kind: "default", Count: 2},
			{Kind: "dropped", Count: 1},
			{Kind: "emitted", Count: 5},
			{Kind: "placeholder", Count: 2},
		},
	}
	if err := writeConvertSummary(&out, report, "out/workflow.yml", "out/report.json"); err != nil {
		t.Fatal(err)
	}
	want := "coverage: 4 converted, 2 approximated, 3 manual; 5 emitted, 2 default, 2 placeholder, 1 dropped, 1 carried\n"
	if !strings.Contains(out.String(), want) {
		t.Fatalf("summary = %q, want coverage line %q", out.String(), want)
	}
}

func TestConvertReportToStdout(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	code, out, errOut := execConvert(t, "convert", path, "--out", outDir, "--report", "-")
	if code != ExitOK {
		t.Fatalf("exit = %d, want 0; stderr: %s", code, errOut)
	}
	report := decodeConvertReport(t, out)
	if report.SchemaVersion != 1 || len(report.Files) != 1 || report.Files[0].NoFile {
		t.Fatalf("report = %+v", report)
	}
	if _, err := os.Lstat(filepath.Join(outDir, convertReportName)); !os.IsNotExist(err) {
		t.Fatalf("report file written despite --report -: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(report.Files[0].Output))); err != nil {
		t.Fatalf("workflow not written: %v", err)
	}
	if !strings.Contains(errOut, "TRL-") {
		t.Fatalf("stderr must carry the diagnostics:\n%s", errOut)
	}
}

func TestConvertOutputFormats(t *testing.T) {
	for _, format := range []string{OutputJSON, OutputJSONL} {
		t.Run(format, func(t *testing.T) {
			path, outDir := convertFixture(t, convertCheckoutSource)
			code, out, errOut := execConvert(t, "--output", format, "convert", path, "--out", outDir)
			if code != ExitOK {
				t.Fatalf("exit = %d, want 0; stderr: %s", code, errOut)
			}
			report := decodeConvertReport(t, out)
			if report.SchemaVersion != 1 || len(report.Files) != 1 {
				t.Fatalf("report = %+v", report)
			}
			if format == OutputJSONL && strings.Count(strings.TrimRight(out, "\n"), "\n") != 0 {
				t.Fatalf("jsonl stdout must be one line:\n%s", out)
			}
			if file := readConvertReportFile(t, outDir); file.SchemaVersion != 1 {
				t.Fatalf("report file schemaVersion = %d, want 1", file.SchemaVersion)
			}
		})
	}
}

func TestConvertExitCodes(t *testing.T) {
	const manualSource = "steps:\n  - task: NoSuchTask@1\n"
	const scriptOnlySource = "steps:\n  - script: echo hello\n"
	const parseErrorSource = "steps:\n  - script: [unterminated\n"
	const missingTemplateSource = "steps:\n  - template: missing.yml\n"
	tests := []struct {
		name   string
		source string
		args   []string
		want   int
	}{
		{"clean default", convertCheckoutSource, nil, ExitOK},
		{"manual placeholder default", manualSource, nil, ExitOK},
		{"manual placeholder fail-on manual", manualSource, []string{"--fail-on", "manual"}, ExitPolicy},
		{"manual placeholder fail-on warning", manualSource, []string{"--fail-on", "warning"}, ExitPolicy},
		// The synthesized default stage is a needs-manual disposition in this slice (EXIT-022).
		{"script-only fail-on manual", scriptOnlySource, []string{"--fail-on", "manual"}, ExitPolicy},
		{"approximated fail-on warning", convertCheckoutSource, []string{"--fail-on", "warning"}, ExitPolicy},
		{"strict keeps emitted file", manualSource, []string{"--strict"}, ExitOK},
		{"strict with fail-on manual", manualSource, []string{"--strict", "--fail-on", "manual"}, ExitPolicy},
		{"parse error", parseErrorSource, nil, ExitError},
		{"missing template", missingTemplateSource, nil, ExitError},
		{"error dominates fail-on", missingTemplateSource, []string{"--fail-on", "warning"}, ExitError},
		{"error dominates strict", missingTemplateSource, []string{"--strict", "--fail-on", "manual"}, ExitError},
		{"invalid fail-on", convertCheckoutSource, []string{"--fail-on", "never"}, ExitUsage},
		{"invalid visibility", convertCheckoutSource, []string{"--target-visibility", "publicish"}, ExitUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, outDir := convertFixture(t, tt.source)
			args := append([]string{"convert", path, "--out", outDir}, tt.args...)
			code, _, errOut := execConvert(t, args...)
			if code != tt.want {
				t.Fatalf("exit = %d, want %d; stderr: %s", code, tt.want, errOut)
			}
			if tt.want == ExitOK || tt.want == ExitPolicy || tt.want == ExitError {
				if report := readConvertReportFile(t, outDir); report.SchemaVersion != 1 {
					t.Fatalf("report schemaVersion = %d, want 1", report.SchemaVersion)
				}
			}
		})
	}
}

func TestConvertStrictFailsFilelessResult(t *testing.T) {
	const source = "variables:\n  - name: x\n    value: y\n"
	path, outDir := convertFixture(t, source)
	code, _, errOut := execConvert(t, "convert", path, "--out", outDir)
	if code != ExitOK {
		t.Fatalf("default exit = %d, want 0; stderr: %s", code, errOut)
	}
	if report := readConvertReportFile(t, outDir); !report.Files[0].NoFile {
		t.Fatalf("fixture must produce no file: %+v", report.Files[0])
	}
	path2, outDir2 := convertFixture(t, source)
	code, _, errOut = execConvert(t, "convert", path2, "--out", outDir2, "--strict")
	if code != ExitError {
		t.Fatalf("strict exit = %d, want 1; stderr: %s", code, errOut)
	}
}

func TestConvertUsageErrors(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	for _, args := range [][]string{
		{"convert"},
		{"convert", path, path},
		{"convert", path, "--out", outDir, "--unknown"},
	} {
		code, _, _ := execConvert(t, args...)
		if code != ExitUsage {
			t.Fatalf("args %v: exit = %d, want 64", args, code)
		}
	}
}

func TestConvertCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	code := Execute(ctx, []string{"convert", "whatever.yml"}, IO{
		Out: &out, Err: &errOut, Getenv: func(string) (string, bool) { return "", false },
	})
	if code != ExitInterrupted {
		t.Fatalf("exit = %d, want 130", code)
	}
}

func TestConvertNeverOverwrites(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	if code, _, errOut := execConvert(t, "convert", path, "--out", outDir); code != ExitOK {
		t.Fatalf("first run exit = %d; stderr: %s", code, errOut)
	}
	report := readConvertReportFile(t, outDir)
	workflow := filepath.Join(outDir, filepath.FromSlash(report.Files[0].Output))
	before, err := os.ReadFile(workflow)
	if err != nil {
		t.Fatal(err)
	}
	code, _, errOut := execConvert(t, "convert", path, "--out", outDir)
	if code != ExitError {
		t.Fatalf("second run exit = %d, want 1", code)
	}
	if !strings.Contains(errOut, "refusing to overwrite") {
		t.Fatalf("stderr must name the refusal: %s", errOut)
	}
	after, err := os.ReadFile(workflow)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("workflow changed on the refused run: %v", err)
	}
}

func TestConvertReportPathRefusesOverwrite(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	reportPath := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(reportPath, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := execConvert(t, "convert", path, "--out", outDir, "--report", reportPath)
	if code != ExitError {
		t.Fatalf("exit = %d, want 1; stderr: %s", code, errOut)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil || string(data) != "keep" {
		t.Fatalf("existing report changed: %v", err)
	}
}

func TestConvertInputOutsideCwd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "azure-pipelines.yml")
	if err := os.WriteFile(path, []byte(convertCheckoutSource), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := execConvert(t, "convert", path, "--out", filepath.Join(dir, "out"))
	if code != ExitError {
		t.Fatalf("exit = %d, want 1; stderr: %s", code, errOut)
	}
	if !strings.Contains(errOut, "repository-relative") {
		t.Fatalf("stderr must explain the refusal: %s", errOut)
	}
}

func TestConvertOutputPathGuard(t *testing.T) {
	for _, name := range []string{"../evil.yml", "a/../../evil.yml", "..", "/etc/passwd"} {
		if _, err := convertOutputPath("out", name); err == nil {
			t.Fatalf("convertOutputPath(out, %q) accepted an escaping path", name)
		}
	}
	got, err := convertOutputPath("out", ".github/workflows/build.yml")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("out", ".github", "workflows", "build.yml"); got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

func TestConvertOutputSymlinkEscape(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	outside := t.TempDir()
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(outDir, ".github")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	code, _, errOut := execConvert(t, "convert", path, "--out", outDir)
	if code != ExitError {
		t.Fatalf("exit = %d, want 1; stderr: %s", code, errOut)
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("wrote through the symlink: %v err=%v", entries, err)
	}
}

func TestConvertReportFailureRemovesWorkflow(t *testing.T) {
	path, outDir := convertFixture(t, convertCheckoutSource)
	// Absent at the pre-check, a directory once the workflow is written: the
	// report write fails after the workflow exists, on every OS.
	report := filepath.Join(outDir, ".github")
	code, _, errOut := execConvert(t, "convert", path, "--out", outDir, "--report", report)
	if code != ExitError {
		t.Fatalf("exit = %d, want 1; stderr: %s", code, errOut)
	}
	var files []string
	err := filepath.WalkDir(outDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil || len(files) != 0 {
		t.Fatalf("partial output left behind: %v err=%v", files, err)
	}
}

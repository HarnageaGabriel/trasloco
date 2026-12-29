package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/convert"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit"
	"github.com/HarnageaGabriel/trasloco/internal/engine"
)

const convertReportName = "trasloco-convert-report.json"

type convertOptions struct {
	out                     string
	strict                  bool
	failOn                  string
	report                  string
	targetVisibility        string
	allowPermissionWidening bool
}

func newConvertCmd(a *app) *cobra.Command {
	options := convertOptions{}
	cmd := &cobra.Command{
		Use:   "convert <file>",
		Short: "Convert an Azure Pipelines definition to GitHub Actions (preview)",
		Long: `Convert one Azure Pipelines YAML file to a GitHub Actions workflow.

Status: preview. Only the first conversion slice is implemented; unsupported
constructs become explicit placeholders or diagnostics, never silent drops.

The workflow is written under --out (default: config output.dir, otherwise
"out") at the repository-relative path chosen by the emitter, and the report
is written to <out>/` + convertReportName + ` unless --report overrides the
location. Existing files are never overwritten. --report - writes the JSON
report to stdout instead of a file; otherwise stdout carries a summary (text)
or the report (json/jsonl via the root --output flag), and diagnostics always
go to stderr.

Exit codes: 0 conversion completed (manual placeholders may remain), 1 an
operational error or an error-severity diagnostic (also when --strict refuses
a file), 5 a --fail-on manual|warning threshold was exceeded, 64 usage error,
130 cancellation. Exit 1 wins over exit 5.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runConvert(cmd.Context(), a, options, args[0])
		},
	}
	cmd.Annotations = map[string]string{annotationNeedsConfig: "true"}
	cmd.Flags().StringVar(&options.out, "out", "", "output directory (default: config output.dir, otherwise \"out\")")
	cmd.Flags().BoolVar(&options.strict, "strict", false, "refuse the workflow file when an error-severity diagnostic was reported; a file-less result fails the run")
	cmd.Flags().StringVar(&options.failOn, "fail-on", "", "exit 5 when a threshold is exceeded: manual or warning")
	cmd.Flags().StringVar(&options.report, "report", "", "report path (default: <out>/"+convertReportName+"; \"-\" writes the JSON report to stdout)")
	cmd.Flags().StringVar(&options.targetVisibility, "target-visibility", "unknown", "target repository visibility: public, private or unknown")
	cmd.Flags().BoolVar(&options.allowPermissionWidening, "allow-permission-widening", false, "permit job-level token grants above the checkout baseline")
	return cmd
}

func runConvert(ctx context.Context, a *app, options convertOptions, path string) error {
	failOn, err := convert.ParseFailOn(options.failOn)
	if err != nil {
		return usageError(err)
	}
	visibility, err := parseConvertVisibility(options.targetVisibility)
	if err != nil {
		return usageError(err)
	}
	outDir := options.out
	if outDir == "" {
		outDir = a.cfg.Output.Dir
	}
	if outDir == "" {
		outDir = "out"
	}

	data, _, err := readModernizeWriteSource(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	inputPath, err := convertInputPath(path)
	if err != nil {
		return err
	}
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.Load(ctx, catalogdata.FS, collector)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}
	result, err := engine.Convert(ctx, inputPath, data, engine.ConvertOptions{
		Actions: catalog.ActionsLock{Actions: cat.Actions},
		Emit: emit.Options{
			Strict:                  options.strict,
			TargetVisibility:        visibility,
			AllowPermissionWidening: options.allowPermissionWidening,
		},
		Redactor: a.io.Redactor,
	})
	if err != nil {
		return err
	}
	for _, d := range result.Report.Files[0].Diagnostics {
		location := inputPath
		if d.Source != nil {
			location = fmt.Sprintf("%s:%d:%d", d.Source.File, d.Source.Line, d.Source.Col)
		}
		_, _ = fmt.Fprintf(a.io.Err, "%s: %s: %s: %s\n", d.Severity, location, d.Code, d.Message)
	}

	encoded, err := convert.Encode(result.Report)
	if err != nil {
		return err
	}
	var workflowPath, workflowRel string
	if result.File != nil {
		workflowPath, err = convertOutputPath(outDir, result.File.Path)
		if err != nil {
			return err
		}
		workflowRel, err = filepath.Rel(outDir, workflowPath)
		if err != nil {
			return err
		}
	}
	reportPath := options.report
	if reportPath == "" {
		reportPath = filepath.Join(outDir, convertReportName)
	}
	targets := []string{workflowPath}
	if options.report != "-" {
		targets = append(targets, reportPath)
	}
	for _, target := range targets {
		if target == "" {
			continue
		}
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("refusing to overwrite %s", target)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	var root *os.Root
	if result.File != nil {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return err
		}
		root, err = os.OpenRoot(outDir)
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		if err := writeConvertRootFile(root, workflowRel, result.File.Data); err != nil {
			return err
		}
	}
	if options.report != "-" {
		if err := writeConvertFile(reportPath, encoded); err != nil {
			if root != nil {
				_ = root.Remove(workflowRel)
			}
			return err
		}
	}

	if options.report == "-" {
		if _, err := a.io.Out.Write(encoded); err != nil {
			return err
		}
	} else {
		switch a.output {
		case OutputJSON:
			if _, err := a.io.Out.Write(encoded); err != nil {
				return err
			}
		case OutputJSONL:
			line, err := json.Marshal(result.Report)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(a.io.Out, "%s\n", line); err != nil {
				return err
			}
		default:
			if err := writeConvertSummary(a.io.Out, result.Report, workflowPath, reportPath); err != nil {
				return err
			}
		}
	}

	switch convert.ExitCode(result.Report, convert.Policy{Strict: options.strict, FailOn: failOn}) {
	case convert.ExitError:
		return WithExitCode(ExitError, errors.New("conversion failed; see the diagnostics on stderr"))
	case convert.ExitPolicy:
		return WithExitCode(ExitPolicy, errors.New(""))
	}
	return nil
}

// convertInputPath returns the repository-relative input path the resolver
// and the report require: relative to the current directory, never escaping.
func convertInputPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	// Rel fails across Windows drives: that is also "outside the current directory".
	rel, err := filepath.Rel(cwd, absolute)
	rel = filepath.ToSlash(rel)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%s: input must be inside the current directory (the report needs a repository-relative path)", path)
	}
	return rel, nil
}

func parseConvertVisibility(value string) (emit.TargetVisibility, error) {
	switch value {
	case string(emit.VisibilityUnknown), string(emit.VisibilityPublic), string(emit.VisibilityPrivate):
		return emit.TargetVisibility(value), nil
	default:
		return "", fmt.Errorf("invalid --target-visibility %q (want public, private or unknown)", value)
	}
}

// convertOutputPath joins the emitted repository-relative path onto the
// output directory and refuses any path that escapes it.
func convertOutputPath(dir, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.VolumeName(clean) != "" || strings.HasPrefix(clean, string(filepath.Separator)) {
		return "", fmt.Errorf("emitted path %q is absolute", name)
	}
	target := filepath.Join(dir, clean)
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("emitted path %q escapes the output directory", name)
	}
	return target, nil
}

// writeConvertFile creates a new file (0600, directories 0700) and never
// replaces an existing one, even under a concurrent create.
func writeConvertFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return writeConvertRootFile(root, filepath.Base(path), data)
}

// writeConvertRootFile creates name under root (directories 0700, file 0600),
// never following symlinks or junctions out of root and never replacing an
// existing file, even under a concurrent create.
func writeConvertRootFile(root *os.Root, name string, data []byte) error {
	if dir := filepath.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("refusing to overwrite %s", filepath.Join(root.Name(), name))
		}
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = root.Remove(name)
		return err
	}
	return file.Close()
}

func writeConvertSummary(out io.Writer, report convert.Report, workflowPath, reportPath string) error {
	line := "no workflow emitted"
	if workflowPath != "" {
		line = "converted -> " + filepath.ToSlash(workflowPath)
	}
	totals := report.Totals
	kindCount := func(kind string) int {
		for _, disposition := range report.Dispositions {
			if disposition.Kind == kind {
				return disposition.Count
			}
		}
		return 0
	}
	_, err := fmt.Fprintf(out, "%s\ncoverage: %d converted, %d approximated, %d manual; %d emitted, %d default, %d placeholder, %d dropped, %d carried\nreport: %s\n",
		line, totals.Converted, totals.Approximated, totals.Manual,
		kindCount(string(emit.DispositionEmitted)), kindCount(string(emit.DispositionDefault)),
		kindCount(string(emit.DispositionPlaceholder)), kindCount(string(emit.DispositionDropped)),
		kindCount(string(emit.DispositionCarried)), filepath.ToSlash(reportPath))
	return err
}

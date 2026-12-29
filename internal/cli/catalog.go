package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
)

func newCatalogLintCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "lint",
		Short: "Validate the embedded task and action catalog",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runCatalogLint(cmd.Context(), a)
		},
	}
}

func runCatalogLint(ctx context.Context, a *app) error {
	return runCatalogLintFS(ctx, a, catalogdata.FS)
}

func runCatalogLintFS(ctx context.Context, a *app, fsys fs.FS) error {
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	_, err := catalog.LoadRequired(ctx, fsys, collector)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if a.output == OutputJSON || a.output == OutputJSONL {
			data, marshalErr := json.Marshal(struct {
				Valid       bool              `json:"valid"`
				Diagnostics []diag.Diagnostic `json:"diagnostics"`
			}{Diagnostics: collector.List()})
			if marshalErr != nil {
				return marshalErr
			}
			_, _ = fmt.Fprintf(a.io.Out, "%s\n", data)
		} else {
			for _, finding := range collector.List() {
				file := "catalog"
				if finding.Source != nil && finding.Source.File != "" {
					file = finding.Source.File
				}
				_, _ = fmt.Fprintf(a.io.Err, "%s: %s: %s: %s\n", finding.Severity, file, finding.Code, finding.Message)
			}
		}
		return WithExitCode(ExitError, errors.New("catalog validation failed"))
	}

	switch a.output {
	case OutputJSON, OutputJSONL:
		data, marshalErr := json.Marshal(struct {
			Valid bool `json:"valid"`
		}{Valid: true})
		if marshalErr != nil {
			return marshalErr
		}
		_, writeErr := fmt.Fprintf(a.io.Out, "%s\n", data)
		return writeErr
	default:
		_, writeErr := fmt.Fprintln(a.io.Out, "catalog valid")
		return writeErr
	}
}

func newCatalogCoverageCmd(a *app) *cobra.Command {
	return &cobra.Command{Use: "coverage", Short: "Report task mapping support", Args: usageArgs(cobra.NoArgs), RunE: func(cmd *cobra.Command, _ []string) error { return runCatalogCoverage(cmd.Context(), a) }}
}

func runCatalogCoverage(ctx context.Context, a *app) error {
	return runCatalogCoverageFS(ctx, a, catalogdata.FS)
}

func runCatalogCoverageFS(ctx context.Context, a *app, fsys fs.FS) error {
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.LoadRequired(ctx, fsys, collector)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return WithExitCode(ExitError, errors.New("catalog validation failed"))
	}
	report := cat.Coverage()
	if a.output == OutputJSON || a.output == OutputJSONL {
		return json.NewEncoder(a.io.Out).Encode(report)
	}
	if _, err := fmt.Fprintf(a.io.Out, "total: %d; convert: %d; modernize: %d; manual: %d; unsupported: %d\n", report.Totals.Total, report.Totals.Convert, report.Totals.Modernize, report.Totals.Manual, report.Totals.Unsupported); err != nil {
		return err
	}
	for _, task := range report.Tasks {
		if _, err := fmt.Fprintf(a.io.Out, "%s@%d: %s\n", task.Name, task.Major, task.Disposition); err != nil {
			return err
		}
	}
	return nil
}

func newCatalogTestCmd(a *app) *cobra.Command {
	return &cobra.Command{Use: "test", Short: "Run the catalog modernization vectors", Args: usageArgs(cobra.NoArgs), RunE: func(cmd *cobra.Command, _ []string) error { return runCatalogTest(cmd.Context(), a) }}
}

func runCatalogTest(ctx context.Context, a *app) error {
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.LoadRequired(ctx, catalogdata.FS, collector)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return WithExitCode(ExitError, errors.New("catalog validation failed"))
	}
	data, err := os.ReadFile("docs/spec/modernize-ado.md")
	if err != nil {
		return WithExitCode(ExitError, errors.New("catalog test: modernization specification unavailable"))
	}
	vectors, err := modernize.LoadVectors(data)
	if err != nil {
		return WithExitCode(ExitError, fmt.Errorf("catalog test: %w", err))
	}
	report := modernize.RunVectors(ctx, cat, vectors)
	switch a.output {
	case OutputJSON, OutputJSONL:
		if err := json.NewEncoder(a.io.Out).Encode(report); err != nil {
			return err
		}
	case OutputText:
		if report.Valid {
			if _, err := fmt.Fprintf(a.io.Out, "catalog tests passed: %d\n", report.Total); err != nil {
				return err
			}
		} else {
			_, _ = fmt.Fprintf(a.io.Out, "catalog tests failed: %d/%d passed\n", report.Passed, report.Total)
			for _, failure := range report.Failures {
				_, _ = fmt.Fprintf(a.io.Out, "%s: %s: %s\n", failure.Task, failure.Vector, failure.Message)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if report.Valid {
		return nil
	}
	return WithExitCode(ResolveExitCode(OutcomeSummary{Succeeded: report.Passed, Failed: len(report.Failures), Command: "catalog"}), errors.New("catalog tests failed"))
}

type catalogSearchResult struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Major int    `json:"major"`
}

func newCatalogSearchCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "search <name|name@version|alias>",
		Short: "Find a task in the embedded catalog",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCatalogSearch(cmd.Context(), a, args[0])
		},
	}
}

func runCatalogSearch(ctx context.Context, a *app, ref string) error {
	return runCatalogSearchFS(ctx, a, catalogdata.FS, ref)
}

func runCatalogSearchFS(ctx context.Context, a *app, fsys fs.FS, ref string) error {
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	catalog, err := catalog.LoadRequired(ctx, fsys, collector)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return WithExitCode(ExitError, errors.New("catalog validation failed"))
	}
	task, version, found := catalog.ResolveTaskVersion(ref)
	if !found {
		return WithExitCode(ExitError, fmt.Errorf("catalog search: no task matched %q", ref))
	}
	result := catalogSearchResult{Name: task.Name, ID: task.ID, Major: version.Major}
	if a.output == OutputJSON || a.output == OutputJSONL {
		return json.NewEncoder(a.io.Out).Encode(result)
	}
	_, err = fmt.Fprintf(a.io.Out, "%s@%d (%s)\n", result.Name, result.Major, result.ID)
	return err
}

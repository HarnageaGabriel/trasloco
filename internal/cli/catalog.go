package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/spf13/cobra"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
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

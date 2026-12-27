package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	_, err := catalog.Load(ctx, catalogdata.FS, collector)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		for _, finding := range collector.List() {
			file := "catalog"
			if finding.Source != nil && finding.Source.File != "" {
				file = finding.Source.File
			}
			_, _ = fmt.Fprintf(a.io.Err, "%s: %s: %s: %s\n", finding.Severity, file, finding.Code, finding.Message)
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

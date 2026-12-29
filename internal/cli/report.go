package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/spf13/cobra"

	"github.com/HarnageaGabriel/trasloco/internal/report"
)

func newReportCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use: "report <result.json>...", Short: "Render existing migration results offline",
		Args: usageArgs(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error { return runReport(cmd.Context(), a, args) },
	}
}

func runReport(ctx context.Context, a *app, paths []string) error {
	items := make([]report.Item, 0, len(paths))
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, err := os.Open(path) //nolint:gosec // report paths are explicit CLI inputs.
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(file, report.MaxInputBytes+1))
		closeErr := file.Close()
		if readErr != nil {
			return fmt.Errorf("%s: %w", path, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("%s: %w", path, closeErr)
		}
		item, err := report.Decode(path, data)
		if err != nil {
			return err
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	if a.output == OutputJSON || a.output == OutputJSONL {
		data, err := report.JSON(items, a.io.Redactor)
		if err != nil {
			return err
		}
		_, err = a.io.Out.Write(data)
		return err
	}
	return report.Markdown(a.io.Out, items, a.io.Redactor)
}

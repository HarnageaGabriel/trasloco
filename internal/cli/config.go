package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/HarnageaGabriel/trasloco/internal/config"
)

func newConfigCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage trasloco configuration",
		Args:  usageArgs(cobra.NoArgs),
	}
	cmd.AddCommand(newConfigValidateCmd(a))
	return cmd
}

func newConfigValidateCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "validate [path]",
		Short: "Validate a configuration file",
		Long: `Validate the configuration file against the embedded schema and
semantic rules. The optional path defaults to --config, then
TRASLOCO_CONFIG, then trasloco.yaml when that file exists.

Exit codes: 0 valid, 64 invalid configuration, missing file, or usage error.
Diagnostics identify field paths and never print values from the file.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(_ *cobra.Command, args []string) error {
			path := ""
			if len(args) == 1 {
				path = args[0]
				if a.configPath != "" {
					return usageError(errors.New("config validate path cannot be combined with --config"))
				}
			} else if a.configPath != "" {
				path = a.configPath
			} else if env, ok := a.io.Getenv("TRASLOCO_CONFIG"); ok {
				path = env
			}
			if path == "" {
				path = config.DefaultFile
			}
			if _, err := config.ValidateFile(path); err != nil {
				return usageError(safeConfigValidationError(path, err))
			}
			_, err := fmt.Fprintf(a.io.Out, "valid: %s\n", path)
			return err
		},
	}
	return cmd
}

func safeConfigValidationError(path string, err error) error {
	var ve *config.ValidationError
	if errors.As(err, &ve) {
		lines := make([]string, 0, 1+len(ve.Problems))
		lines = append(lines, fmt.Sprintf("%s: invalid configuration", pathOrDefault(path)))
		for _, problem := range ve.Problems {
			lines = append(lines, fmt.Sprintf("  %s", problem.Error()))
		}
		return errors.New(strings.Join(lines, "\n"))
	}
	return fmt.Errorf("%s: unable to validate configuration file", pathOrDefault(path))
}

func pathOrDefault(path string) string {
	if path == "" {
		return config.DefaultFile
	}
	return path
}

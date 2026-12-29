package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/HarnageaGabriel/trasloco/internal/config"
)

const starterConfig = "version: 1\n"

func newInitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "init [path]",
		Short: "Create a starter configuration file",
		Long: `Create a minimal, credential-free configuration file. The optional
path defaults to --config, then trasloco.yaml. Existing files are never
overwritten.`,
		Args: usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(_ *cobra.Command, args []string) error {
			path := a.configPath
			if len(args) == 1 {
				if path != "" {
					return usageError(errors.New("init path cannot be combined with --config"))
				}
				path = args[0]
			}
			if path == "" {
				path = config.DefaultFile
			}
			if err := createStarterConfig(path); err != nil {
				return err
			}
			if a.output == OutputJSON || a.output == OutputJSONL {
				enc := json.NewEncoder(a.io.Out)
				if a.output == OutputJSON {
					enc.SetIndent("", "  ")
				}
				return enc.Encode(map[string]string{"created": path})
			}
			_, err := fmt.Fprintf(a.io.Out, "created: %s\n", path)
			return err
		},
	}
}

func createStarterConfig(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the path is given by the user on purpose.
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("init: refusing to overwrite existing file %s", path)
		}
		return fmt.Errorf("init: create %s: %w", path, err)
	}
	if _, err := f.WriteString(starterConfig); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("init: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("init: close %s: %w", path, err)
	}
	return nil
}

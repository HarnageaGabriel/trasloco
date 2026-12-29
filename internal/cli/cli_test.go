package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/HarnageaGabriel/trasloco/internal/config"
)

func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"trasloco": func() {
			os.Exit(Execute(context.Background(), os.Args[1:], IO{
				Out: os.Stdout, Err: os.Stderr, Getenv: os.LookupEnv,
			}))
		},
	})
}

func TestConfigValidate(t *testing.T) {
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.yaml")
	if err := os.WriteFile(valid, []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if got := Execute(context.Background(), []string{"config", "validate", valid}, IO{Out: &out, Err: &errOut}); got != ExitOK {
		t.Fatalf("valid config exit = %d, stderr: %s", got, errOut.String())
	}

	invalid := filepath.Join(dir, "invalid.yaml")
	secret := "supersecret-value"
	if err := os.WriteFile(invalid, []byte("version: 1\nsource:\n  url: https://user:"+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if got := Execute(context.Background(), []string{"config", "validate", invalid}, IO{Out: &out, Err: &errOut}); got != ExitUsage {
		t.Fatalf("invalid config exit = %d, stderr: %s", got, errOut.String())
	}
	if strings.Contains(errOut.String(), secret) {
		t.Fatalf("validation output leaked secret: %s", errOut.String())
	}
}

func TestInit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "trasloco.yaml")
	var out, errOut bytes.Buffer
	if got := Execute(context.Background(), []string{"init", path}, IO{Out: &out, Err: &errOut}); got != ExitOK {
		t.Fatalf("init exit = %d, stderr: %s", got, errOut.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "version: 1\n" {
		t.Fatalf("init wrote %q", data)
	}
	if _, err := config.ValidateFile(path); err != nil {
		t.Fatalf("generated config does not validate: %v", err)
	}
	if got := Execute(context.Background(), []string{"init", path}, IO{Out: &out, Err: &errOut}); got != ExitError {
		t.Fatalf("second init exit = %d, want %d; stderr: %s", got, ExitError, errOut.String())
	}
}

func TestScripts(t *testing.T) {
	testscript.Run(t, testscript.Params{Dir: "testdata/script"})
}

func TestExitCodes(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"success", []string{"version"}, ExitOK},
		{"unknown flag", []string{"--unknown"}, ExitUsage},
		{"catalog lint", []string{"catalog", "lint"}, ExitOK},
		{"invalid config", []string{"--config", "testdata/script/invalid.yaml", "audit"}, ExitError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			got := Execute(context.Background(), tt.args, IO{
				Out: &out, Err: &errOut, Getenv: func(string) (string, bool) { return "", false },
			})
			if got != tt.want {
				t.Fatalf("Execute() = %d, want %d; stderr: %s", got, tt.want, errOut.String())
			}
		})
	}
}

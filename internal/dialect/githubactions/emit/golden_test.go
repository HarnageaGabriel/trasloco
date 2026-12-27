package emit

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/HarnageaGabriel/trasloco/internal/actionlint"
)

// updateGolden regenerates the expected workflows from the emitted output:
//
//	go test ./internal/dialect/githubactions/emit -run TestGoldenCorpus -update-golden
var updateGolden = flag.Bool("update-golden", false, "update the emitter golden corpus")

// goldenDir holds the corpus: one *.ado.yml input and the matching
// *.workflow.yml expected output per fixture.
const goldenDir = "testdata/golden"

// TestGoldenCorpus emits every corpus pipeline and asserts that the output is
// byte-identical to its golden file and passes internal/actionlint. The corpus
// grows with each mapping task; identical bytes on every operating system keep
// it a cross-OS regression check.
func TestGoldenCorpus(t *testing.T) {
	lock := loadCheckoutEmitLock(t)
	inputs, err := filepath.Glob(filepath.Join(goldenDir, "*.ado.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) == 0 {
		t.Fatalf("no corpus input under %s", goldenDir)
	}
	for _, input := range inputs {
		name := strings.TrimSuffix(filepath.Base(input), ".ado.yml")
		t.Run(name, func(t *testing.T) {
			ado, err := os.ReadFile(input)
			if err != nil {
				t.Fatal(err)
			}
			result, _ := checkoutEmitRun(t, string(ado), lock, Options{})
			if len(result.Files) != 1 {
				t.Fatalf("files = %d, want 1 (diagnostics: %v)", len(result.Files), result.Diagnostics)
			}
			file := result.Files[0]
			findings, err := actionlint.Validate(context.Background(), file.Path, file.Data)
			if err != nil {
				t.Fatalf("actionlint: %v", err)
			}
			if len(findings) != 0 {
				t.Fatalf("actionlint findings: %+v\n%s", findings, file.Data)
			}
			golden := filepath.Join(goldenDir, name+".workflow.yml")
			if *updateGolden {
				if err := os.WriteFile(golden, file.Data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(string(want), string(file.Data)); diff != "" {
				t.Errorf("workflow does not match %s (-want +got):\n%s", golden, diff)
			}
		})
	}
}

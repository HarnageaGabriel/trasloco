package emit

import (
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
)

func TestMergedMapJobVariableShadowsMatrixEnv(t *testing.T) {
	var merged mergedMap
	if err := merged.put("job:build#matrix", "MODE", model.String("${{ matrix.mode }}")); err != nil {
		t.Fatal(err)
	}
	if err := merged.put("variable:job:build/0/MODE", "MODE", model.String("job")); err != nil {
		t.Fatal(err)
	}
	if got := merged.entries["MODE"].value.Value; got != "job" {
		t.Fatalf("MODE = %q, want job variable", got)
	}
}

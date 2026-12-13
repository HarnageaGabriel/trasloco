package emit

import (
	"encoding/json"
	"testing"

	goyaml "go.yaml.in/yaml/v3"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/google/go-cmp/cmp"
)

// TestEmitRunStepsCanary runs the real emit path end to end with a run step
// whose env references a declared secret both ways (typed secrets reference
// and declared-secret macro). The declaration's canary value stays out of the
// file bytes, the diagnostics, the dispositions and the collector (INV-04);
// the env entries render the secret reference and RequiredSecrets lists the
// normalized name once.
func TestEmitRunStepsCanary(t *testing.T) {
	const canary = "s3cr3t-canary-e8-0002"
	pipeline := secretsEmitPipeline(canary)
	// The registered Runners concern placeholders a job without a mappable
	// runner, and issue #121 reverts the step claims inside it: the canary
	// needs a hosted runner so the run step renders.
	pipeline.Jobs[0].Runner = ir.RunnerReq{Image: "ubuntu-24.04"}
	step := &pipeline.Jobs[0].Steps[0]
	step.Run = &ir.RunStep{Script: "echo x", Shell: "bash"}
	var env ir.OrderedMapBuilder[ir.Expr]
	env.Set("VALUE", ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefSecrets, Path: []string{"zeta.token"}}})
	env.Set("MACRO", ir.Expr{Kind: ir.ExprMacro, Macro: &ir.MacroExpr{Name: "zeta.token", Declared: true, Secret: true}})
	step.Env = env.Build()

	collector := diag.NewCollector()
	got := Emit(pipeline, catalog.ActionsLock{}, stubNaming{}, Options{}, collector)
	if len(got.Files) != 1 {
		t.Fatalf("files = %d, want 1 (diagnostics: %v)", len(got.Files), got.Diagnostics)
	}
	for _, file := range got.Files {
		secretsEmitCheckCanary(t, "file "+file.Path, file.Data, canary)
	}
	checks := []struct {
		label string
		value any
	}{
		{"diagnostics", got.Diagnostics},
		{"collector findings", collector.List()},
		{"dispositions", got.Dispositions},
		{"output elements", got.OutputElements},
		{"requiredSecrets", got.RequiredSecrets},
	}
	for _, check := range checks {
		encoded, err := json.Marshal(check.value)
		if err != nil {
			t.Fatal(err)
		}
		secretsEmitCheckCanary(t, check.label, encoded, canary)
	}

	want := []string{"ALPHA_KEY", "DB_PASSWORD", "N_9LIVES", "ZETA_TOKEN"}
	if diff := cmp.Diff(want, got.RequiredSecrets); diff != "" {
		t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
	}

	var root goyaml.Node
	if err := goyaml.Unmarshal(got.Files[0].Data, &root); err != nil {
		t.Fatal(err)
	}
	steps := checkoutEmitLookup(t, checkoutEmitLookup(t, checkoutEmitLookup(t,
		root.Content[0], "jobs"), "build"), "steps")
	if steps == nil || len(steps.Content) != 1 {
		t.Fatalf("steps = %+v, want one run step:\n%s", steps, got.Files[0].Data)
	}
	stepEnv := checkoutEmitLookup(t, steps.Content[0], "env")
	for _, key := range []string{"VALUE", "MACRO"} {
		entry := checkoutEmitLookup(t, stepEnv, key)
		if entry == nil || entry.Value != "${{ secrets.ZETA_TOKEN }}" {
			t.Errorf("env %s = %+v, want the secret reference:\n%s", key, entry, got.Files[0].Data)
		}
	}
	if run := checkoutEmitLookup(t, steps.Content[0], "run"); run == nil || run.Value != "echo x" {
		t.Errorf("run = %+v, want the IR script unchanged", run)
	}
}

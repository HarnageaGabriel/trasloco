package mapping

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

func TestSetupActions(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: setupNodeAction, Version: "v7", SHA: strings.Repeat("a", 40), RunsUsing: "node24"},
		{Name: setupPythonAction, Version: "v7", SHA: strings.Repeat("b", 40), RunsUsing: "node24"},
	}}
	cases := []struct{ name, task, input, key string }{
		{"node", "NodeTool", "20.x", "node-version"},
		{"python", "UsePythonVersion", "3.12", "python-version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("versionSpec", ir.StringLiteral(tc.input))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "setup", Name: "setup", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: tc.task, Version: "0", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "emitted" || step.With[0].Key != tc.key || step.With[0].Value.Value != tc.input {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
		})
	}
}

func TestSetupActionFallbackDoesNotLeakSecretLikeInputs(t *testing.T) {
	for _, secret := range []string{"$(MY_SECRET)", "${{ secrets.X }}"} {
		t.Run(secret, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("versionSpec", ir.StringLiteral(secret))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "setup", Name: "setup", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "NodeTool", Version: "0", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			if out.Outcomes[0].Disposition.Kind != "placeholder" {
				t.Fatalf("outcome=%+v", out.Outcomes[0])
			}
			for _, finding := range out.Outcomes[0].Diagnostics {
				if strings.Contains(finding.Message, secret) {
					t.Fatalf("diagnostic leaked %q: %+v", secret, finding)
				}
			}
			step := out.Fragments[0].Steps[0]
			if strings.Contains(step.Step.Uses, secret) || len(step.With) != 0 {
				t.Fatalf("output leaked %q: %+v", secret, step)
			}
		})
	}
}

func TestSetupActionSpecVectors(t *testing.T) {
	data, err := os.ReadFile(emitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: setupNodeAction, Version: "v7.1.0", SHA: "949feb2413d6458794dcd2491c4babbbce0c15c1", RunsUsing: "node24"},
		{Name: setupPythonAction, Version: "v7.0.0", SHA: "5fda3b95a4ea91299a34e894583c3862153e4b97", RunsUsing: "node24"},
	}}
	for _, id := range []string{"EMITV-083", "EMITV-084"} {
		t.Run(id, func(t *testing.T) {
			block := strings.SplitN(string(data), "#### "+id, 2)
			if len(block) != 2 {
				t.Fatalf("%s not found", id)
			}
			ado := fencedBlock(t, block[1], "yaml ado")
			gha := fencedBlock(t, block[1], "yaml gha fragment")
			pipeline, err := normalize.Pipeline(context.Background(), parse.Source("azure-pipelines.yml", []byte(ado), diag.NewCollector()), normalize.Options{RepositoryType: normalize.RepositoryGitHub})
			if err != nil {
				t.Fatal(err)
			}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			compareFragment(t, model.Seq(stepGotSteps(pipeline, out)...), model.Seq(stepWantSteps(t, gha)...))
		})
	}
}

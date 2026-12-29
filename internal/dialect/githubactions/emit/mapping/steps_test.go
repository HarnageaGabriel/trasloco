package mapping

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	goyaml "go.yaml.in/yaml/v3"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/HarnageaGabriel/trasloco/internal/naming"
)

// loadStepVectors loads the run-step EMITV bodies of sections 7.4 and 7.5.
// The checkout, task and option vectors belong to other concerns.
func loadStepVectors(t *testing.T) []triggerVector {
	t.Helper()
	data, err := os.ReadFile(emitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	wanted := map[string]bool{
		"EMITV-036": true, "EMITV-037": true, "EMITV-038": true, "EMITV-039": true,
		"EMITV-040": true, "EMITV-041": true, "EMITV-042": true, "EMITV-045": true,
		"EMITV-048": true, "EMITV-049": true, "EMITV-050": true,
		"EMITV-053": true, "EMITV-054": true, "EMITV-055": true,
		"EMITV-057": true, "EMITV-058": true,
	}
	sections := []struct{ start, end string }{
		{"### 7.4 Steps, shells and checkout", "### 7.5 "},
		{"### 7.5 Variables, environment and secrets", "### 7.6 "},
	}
	var vectors []triggerVector
	for _, section := range sections {
		start := strings.Index(text, section.start)
		end := strings.Index(text, section.end)
		if start < 0 || end < 0 || end <= start {
			t.Fatalf("step vector section %q not found in emit-gha.md", section.start)
		}
		for _, block := range strings.Split(text[start:end], "#### EMITV-")[1:] {
			id := "EMITV-" + block[:3]
			if !wanted[id] {
				continue
			}
			ado := fencedBlock(t, block, "yaml ado")
			gha := fencedBlock(t, block, "yaml gha fragment")
			if gha == "" {
				gha = fencedBlock(t, block, "yaml gha full")
			}
			if ado == "" || gha == "" {
				t.Fatalf("%s: missing ado or gha body", id)
			}
			vectors = append(vectors, triggerVector{id: id, ado: ado, gha: gha})
		}
	}
	if len(vectors) != len(wanted) {
		t.Fatalf("loaded %d step vectors, want %d", len(vectors), len(wanted))
	}
	return vectors
}

// TestRunStepVectors runs the run-step EMITV inputs through the reader and the
// Steps mapper and compares the step mappings against the normative fragments.
// Keys of other concerns (if, timeout-minutes, continue-on-error, uses, with)
// reduce to the fragment wildcard.
func TestRunStepVectors(t *testing.T) {
	wantCodes := map[string][]string{
		"EMITV-041": {"TRL-CONV-0001"},
		"EMITV-048": {"TRL-CONV-0003"},
		"EMITV-049": {"TRL-CONV-0003", "TRL-CONV-0003", "TRL-CONV-0003"},
		"EMITV-053": {"TRL-EMIT-0008"},
		"EMITV-054": {"TRL-CONV-0003"},
		"EMITV-055": {"TRL-CONV-0003"},
	}
	for _, vector := range loadStepVectors(t) {
		t.Run(vector.id, func(t *testing.T) {
			parsed := parse.Source("azure-pipelines.yml", []byte(vector.ado), diag.NewCollector())
			pipeline, err := normalize.Pipeline(context.Background(), parsed, normalize.Options{
				RepositoryType: normalize.RepositoryGitHub,
			})
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			got := model.Seq(stepGotSteps(pipeline, out)...)
			want := model.Seq(stepWantSteps(t, vector.gha)...)
			compareFragment(t, got, want)
			var codes []string
			for _, outcome := range out.Outcomes {
				for _, finding := range outcome.Diagnostics {
					codes = append(codes, finding.Code)
				}
			}
			if diff := cmp.Diff(wantCodes[vector.id], codes); diff != "" {
				t.Errorf("emit-stage codes mismatch (-want +got):\n%s", diff)
			}
			for _, fragment := range out.Fragments {
				for _, step := range fragment.Steps {
					if step.Step.Uses != "" || len(step.With) > 0 {
						t.Errorf("run step %q wrote uses/with", step.StepID)
					}
				}
			}
			if vector.id == "EMITV-053" {
				const canary = "s3cr3t-canary-0001"
				encoded, err := json.Marshal(out)
				if err != nil {
					t.Fatal(err)
				}
				for _, form := range []string{canary, strings.ToUpper(canary)} {
					if strings.Contains(string(encoded), form) {
						t.Errorf("mapper result carries the canary form %q", form)
					}
				}
				if diff := cmp.Diff([]string{"DB_PASSWORD"}, out.Fragments[0].RequiredSecrets); diff != "" {
					t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
				}
			}
		})
	}
}

// stepGotSteps renders the mapper fragments in IR step order; a step without
// a fragment becomes the empty mapping wildcard of emit-gha.md 7.1.
func stepGotSteps(pipeline *ir.Pipeline, out Output) []*goyaml.Node {
	fragments := make(map[string][]StepFragment)
	for _, fragment := range out.Fragments {
		for _, step := range fragment.Steps {
			key := step.JobID + "/" + step.StepID
			fragments[key] = append(fragments[key], step)
		}
	}
	var items []*goyaml.Node
	for _, job := range pipeline.Jobs {
		for _, step := range job.Steps {
			mapped := fragments[job.ID+"/"+step.ID]
			switch {
			case len(mapped) == 0:
				items = append(items, model.EmptyMap())
			default:
				for index, fragment := range mapped {
					if fragment.Kind == StepPlaceholder {
						items = append(items, model.Map(model.Pair{Key: "placeholder", Value: model.String(fragment.Code)}))
						continue
					}
					var pairs []model.Pair
					if index == 0 && fragment.Step.Name != "" && strings.HasPrefix(fragment.Step.Run, "printf '%s'") {
						pairs = append(pairs, model.Pair{Key: "name", Value: model.String(fragment.Step.Name)})
					}
					if fragment.Step.Shell != "" {
						pairs = append(pairs, model.Pair{Key: "shell", Value: model.String(fragment.Step.Shell)})
					}
					if fragment.Step.WorkingDirectory != "" {
						pairs = append(pairs, model.Pair{Key: "working-directory", Value: model.String(fragment.Step.WorkingDirectory)})
					}
					if fragment.Step.Uses != "" {
						pairs = append(pairs, model.Pair{Key: "uses", Value: model.String(fragment.Step.Uses)})
					}
					if len(fragment.With) > 0 {
						pairs = append(pairs, model.Pair{Key: "with", Value: envEntriesNode(fragment.With)})
					}
					if len(fragment.Env) > 0 {
						pairs = append(pairs, model.Pair{Key: "env", Value: envEntriesNode(fragment.Env)})
					}
					if fragment.Step.Run != "" {
						pairs = append(pairs, model.Pair{Key: "run", Value: model.String(fragment.Step.Run)})
					}
					items = append(items, model.Map(pairs...))
				}
			}
		}
	}
	return items
}

// stepWantSteps keeps only the step-concern keys of each expected step so
// steps and keys of other concerns compare as wildcards.
func stepWantSteps(t *testing.T, gha string) []*goyaml.Node {
	t.Helper()
	jobs := lookupKey(yamlNode(t, gha), "jobs")
	if jobs == nil {
		t.Fatal("vector output has no jobs mapping")
	}
	var items []*goyaml.Node
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		steps := lookupKey(jobs.Content[i+1], "steps")
		if steps == nil {
			t.Fatal("vector job has no steps")
		}
		for _, item := range steps.Content {
			kept := &goyaml.Node{Kind: goyaml.MappingNode, Tag: "!!map"}
			for j := 0; j+1 < len(item.Content); j += 2 {
				switch item.Content[j].Value {
				case "shell", "working-directory", "uses", "with", "env", "run", "placeholder":
					kept.Content = append(kept.Content, item.Content[j], item.Content[j+1])
				}
			}
			// The checkout action belongs to another mapper.
			if uses := lookupKey(kept, "uses"); uses != nil && strings.HasPrefix(uses.Value, "actions/checkout@") {
				kept = &goyaml.Node{Kind: goyaml.MappingNode, Tag: "!!map"}
			}
			items = append(items, kept)
		}
	}
	return items
}

// TestRunStepShellMatrix covers the shell table of emit-gha.md 5.7 with the
// T5 IR shell semantics: explicit options preserve each flag, missing options
// retain the explicit shell, and an unusable shell placeholders the step.
func TestRunStepShellMatrix(t *testing.T) {
	cases := []struct {
		name    string
		shell   ir.Shell
		options *ir.ShellOptions
		os      string
		want    string
	}{
		{"bash missing options", "bash", nil, "", "bash"},
		{"bash both true", "bash", &ir.ShellOptions{Errexit: true, Pipefail: true}, "", "bash"},
		{"bash both false", "bash", &ir.ShellOptions{}, "", "bash --noprofile --norc {0}"},
		{"bash errexit only", "bash", &ir.ShellOptions{Errexit: true}, "", "bash --noprofile --norc -e {0}"},
		{"bash pipefail only", "bash", &ir.ShellOptions{Pipefail: true}, "", "bash --noprofile --norc -o pipefail {0}"},
		{"pwsh", "pwsh", nil, "windows", "pwsh"},
		{"powershell", "powershell", nil, "linux", "powershell"},
		{"cmd windows", "cmd", nil, "windows", "cmd"},
		{"cmd unknown os", "cmd", nil, "", "cmd"},
		{"cmd linux", "cmd", nil, "linux", ""},
		{"azure-default", "azure-default", nil, "linux", ""},
		{"unknown shell", "fish", nil, "", ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build", "s1").build()
			pipeline.Jobs[0].Runner.OS = testCase.os
			pipeline.Jobs[0].Steps[0].Run = &ir.RunStep{
				Script: "echo x", Shell: testCase.shell, ShellOptions: testCase.options,
			}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(out.Outcomes) != 1 {
				t.Fatalf("outcomes = %d, want 1", len(out.Outcomes))
			}
			outcome := out.Outcomes[0]
			if testCase.want == "" {
				if outcome.Disposition.Kind != "placeholder" || outcome.Disposition.Fidelity != diag.FidelityNeedsManual {
					t.Fatalf("disposition = %+v, want placeholder/needs-manual", outcome.Disposition)
				}
				if diff := cmp.Diff([]string{manualConversionCode}, outcomeCodes(outcome)); diff != "" {
					t.Errorf("codes mismatch (-want +got):\n%s", diff)
				}
				return
			}
			if outcome.Disposition.Kind != "emitted" {
				t.Fatalf("disposition = %+v, want emitted", outcome.Disposition)
			}
			fragment := out.Fragments[0].Steps[0]
			if fragment.Step.Shell != testCase.want {
				t.Errorf("shell = %q, want %q", fragment.Step.Shell, testCase.want)
			}
			if fragment.Step.Run != "echo x" {
				t.Errorf("run = %q, want the IR script unchanged", fragment.Step.Run)
			}
		})
	}
}

// TestRunStepKeepsRecordedFidelity checks that missing shell options retain
// the explicit IR shell and its recorded fidelity (emit-gha.md 5.7).
func TestRunStepKeepsRecordedFidelity(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	step := &pipeline.Jobs[0].Steps[0]
	step.Fidelity = diag.FidelityApproximated
	step.Run = &ir.RunStep{Script: "echo x", Shell: "bash"}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Outcomes[0].Disposition.Fidelity != diag.FidelityApproximated {
		t.Errorf("fidelity = %q, want the recorded approximated", out.Outcomes[0].Disposition.Fidelity)
	}
	if out.Fragments[0].Steps[0].Step.Shell != "bash" {
		t.Errorf("shell = %q, want bash without invented flags", out.Fragments[0].Steps[0].Step.Shell)
	}
}

// TestRunStepKeepsUnclassifiedSubstitution is the acceptance rule: command
// substitution the reader did not classify as a macro stays shell text. The
// emitter consumes macroRefs and never re-scans the script (emit-gha.md 5.9
// rule 6); a classified unresolved macro still placeholders the step.
func TestRunStepKeepsUnclassifiedSubstitution(t *testing.T) {
	ado := "trigger:\n  - main\npool:\n  vmImage: ubuntu-22.04\nsteps:\n" +
		"  - bash: echo $((1+2)) $(date +%s)\n" +
		"  - bash: echo \"now $(date)\"\n"
	parsed := parse.Source("azure-pipelines.yml", []byte(ado), diag.NewCollector())
	pipeline, err := normalize.Pipeline(context.Background(), parsed, normalize.Options{
		RepositoryType: normalize.RepositoryGitHub,
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 2 {
		t.Fatalf("outcomes = %d, want 2", len(out.Outcomes))
	}
	kept := out.Fragments[0].Steps[0]
	if kept.Kind != StepCode || kept.Step.Run != "echo $((1+2)) $(date +%s)" {
		t.Errorf("unclassified substitution = %+v, want the script unchanged", kept)
	}
	if out.Outcomes[0].Disposition.Kind != "emitted" {
		t.Errorf("disposition = %+v, want emitted", out.Outcomes[0].Disposition)
	}
	if out.Outcomes[1].Disposition.Kind != "placeholder" {
		t.Errorf("classified macro disposition = %+v, want placeholder", out.Outcomes[1].Disposition)
	}
}

// runStepPipeline builds a one-step pipeline whose env holds one value.
func runStepPipeline(env ir.OrderedMap[ir.Expr]) *ir.Pipeline {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Jobs[0].Steps[0].Run = &ir.RunStep{Script: "echo x", Shell: "bash"}
	pipeline.Jobs[0].Steps[0].Env = env
	return pipeline
}

func stepEnv(expr ir.Expr) ir.OrderedMap[ir.Expr] {
	var env ir.OrderedMapBuilder[ir.Expr]
	env.Set("VALUE", expr)
	return env.Build()
}

func macroExpr(name string, declared, secret bool) ir.Expr {
	return ir.Expr{Kind: ir.ExprMacro, Macro: &ir.MacroExpr{Name: name, Declared: declared, Secret: secret}}
}

func secretsRefExpr(name string) ir.Expr {
	return ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefSecrets, Path: []string{name}}}
}

// TestRunStepEnvValues covers emit-gha.md 5.9 rules 3 and 5 for step env:
// literals pass the same test as variables, typed secrets references and
// declared-secret macros become ${{ secrets.NAME }}, and every other
// expression placeholders the step.
func TestRunStepEnvValues(t *testing.T) {
	cases := []struct {
		name        string
		expr        ir.Expr
		wantValue   string
		wantCodes   []string
		wantSecrets []string
	}{
		{"literal", ir.StringLiteral("fast"), "fast", []string{}, nil},
		{
			"declared secret macro", macroExpr("SecretTwo", true, true),
			"${{ secrets.SECRETTWO }}",
			[]string{"TRL-NAME-0001", "TRL-EMIT-0008"},
			[]string{"SECRETTWO"},
		},
		{
			"typed secrets reference", secretsRefExpr("SecretTwo"),
			"${{ secrets.SECRETTWO }}",
			[]string{"TRL-NAME-0001", "TRL-EMIT-0008"},
			[]string{"SECRETTWO"},
		},
		{
			"canonical secret name", secretsRefExpr("DB_PASSWORD"),
			"${{ secrets.DB_PASSWORD }}",
			[]string{"TRL-EMIT-0008"},
			[]string{"DB_PASSWORD"},
		},
		{"undeclared macro", macroExpr("SecretTwo", false, false), "", []string{manualConversionCode}, nil},
		{"secret but undeclared macro", macroExpr("SecretTwo", false, true), "", []string{manualConversionCode}, nil},
		{"declared non-secret macro", macroExpr("SecretTwo", true, false), "", []string{manualConversionCode}, nil},
		{
			"variables reference",
			ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefVariables, Path: []string{"x"}}},
			"",
			[]string{untranslatableExprCode},
			nil,
		},
		{
			"call",
			ir.Expr{Kind: ir.ExprCall, Call: &ir.CallExpr{Function: ir.FunctionAnd}},
			"",
			[]string{untranslatableExprCode},
			nil,
		},
		{"deferred literal", ir.StringLiteral("a $(b)"), "", []string{manualConversionCode}, nil},
		{"delimiter literal", ir.StringLiteral("${{ secrets.Y }}"), "", []string{expressionDelimiterCode}, nil},
		{
			"number literal",
			ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralNumber, Number: "1"}},
			"",
			[]string{manualConversionCode},
			nil,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pipeline := runStepPipeline(stepEnv(testCase.expr))
			pipeline.Variables = []ir.Variable{
				secretVariable("SecretTwo", ir.ScopePipeline, ""),
				secretVariable("DB_PASSWORD", ir.ScopePipeline, ""),
			}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			outcome := findOutcome(t, out, QualifyID("step", "build", "s1"))
			if diff := cmp.Diff(testCase.wantCodes, outcomeCodes(outcome)); diff != "" {
				t.Errorf("codes mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(testCase.wantSecrets, out.Fragments[0].RequiredSecrets); diff != "" {
				t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
			}
			if testCase.wantValue == "" {
				if outcome.Disposition.Kind != "placeholder" {
					t.Fatalf("disposition = %+v, want placeholder", outcome.Disposition)
				}
				if len(out.Fragments[0].Steps) != 1 || out.Fragments[0].Steps[0].Kind != StepPlaceholder {
					t.Errorf("fragment = %+v, want a step placeholder", out.Fragments[0].Steps)
				}
				return
			}
			if outcome.Disposition.Kind != "emitted" {
				t.Fatalf("disposition = %+v, want emitted", outcome.Disposition)
			}
			fragment := out.Fragments[0].Steps[0]
			if len(fragment.Env) != 1 || fragment.Env[0].Key != "VALUE" || fragment.Env[0].Value.Value != testCase.wantValue {
				t.Errorf("env = %+v, want VALUE: %q", fragment.Env, testCase.wantValue)
			}
		})
	}
}

// TestRunStepEnvSecretScopes checks that a reference resolves to its
// declaration in any scope through the Secrets concern's naming inventory.
// An ambiguous name keeps the synthetic pipeline identity, whose collision
// suffix (naming.md) keeps it distinct from either declaration's name.
func TestRunStepEnvSecretScopes(t *testing.T) {
	cases := []struct {
		name         string
		declarations []ir.Variable
		reference    string
		want         string
	}{
		{
			"job scope",
			[]ir.Variable{secretVariable("api.key", ir.ScopeJob, "build")},
			"api.key", "${{ secrets.API_KEY }}",
		},
		{
			"stage scope",
			[]ir.Variable{secretVariable("api.key", ir.ScopeStage, "stage-build")},
			"api.key", "${{ secrets.API_KEY }}",
		},
		{
			"environment scope",
			[]ir.Variable{secretVariable("api.key", ir.ScopeEnvironment, "prod")},
			"api.key", "${{ secrets.API_KEY }}",
		},
		{"ambiguous declarations", []ir.Variable{
			secretVariable("dup", ir.ScopePipeline, ""),
			secretVariable("dup", ir.ScopeJob, "build"),
		}, "dup", ""},
		{"undeclared reference", nil, "ghost.token", "${{ secrets.GHOST_TOKEN }}"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pipeline := runStepPipeline(stepEnv(secretsRefExpr(testCase.reference)))
			pipeline.Variables = testCase.declarations
			want := testCase.want
			if want == "" {
				namer, err := naming.New(pipeline, naming.DefaultPolicy())
				if err != nil {
					t.Fatalf("naming.New: %v", err)
				}
				synthetic := ir.SecretRef{Name: testCase.reference, Scope: ir.ScopePipeline, ScopeID: pipeline.ID}
				name, err := namer.SecretName(synthetic)
				if err != nil {
					t.Fatalf("SecretName(synthetic): %v", err)
				}
				if !strings.HasPrefix(name, "DUP__") {
					t.Fatalf("synthetic name = %q, want a DUP__ collision suffix", name)
				}
				want = "${{ secrets." + name + " }}"
			}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			fragment := out.Fragments[0].Steps[0]
			if len(fragment.Env) != 1 || fragment.Env[0].Value.Value != want {
				t.Errorf("env = %+v, want VALUE: %q", fragment.Env, want)
			}
		})
	}
}

// TestRunStepEnvFindingParams pins the TRL-EMIT-0008 parameter: the normalized
// GitHub name, never a value (emit-gha.md section 9, INV-04).
func TestRunStepEnvFindingParams(t *testing.T) {
	pipeline := runStepPipeline(stepEnv(macroExpr("SecretTwo", true, true)))
	pipeline.Variables = []ir.Variable{secretVariable("SecretTwo", ir.ScopePipeline, "")}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	outcome := findOutcome(t, out, QualifyID("step", "build", "s1"))
	if len(outcome.Diagnostics) != 2 {
		t.Fatalf("diagnostics = %v, want TRL-NAME-0001 and TRL-EMIT-0008", outcome.Diagnostics)
	}
	finding := outcome.Diagnostics[1]
	if finding.Code != refFindingCode {
		t.Fatalf("code = %q, want %q", finding.Code, refFindingCode)
	}
	if diff := cmp.Diff(map[string]any{"secret": "SECRETTWO"}, finding.Params); diff != "" {
		t.Errorf("params mismatch (-want +got):\n%s", diff)
	}
}

// TestRunStepRetryApproximated covers the master table retry row: the step is
// emitted without retry and records one approximation (EMITV-041).
func TestRunStepRetryApproximated(t *testing.T) {
	pipeline := runStepPipeline(nil)
	pipeline.Jobs[0].Steps[0].Retry = 2
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	outcome := out.Outcomes[0]
	if outcome.Disposition.Kind != "emitted" || outcome.Disposition.Fidelity != diag.FidelityApproximated {
		t.Errorf("disposition = %+v, want emitted/approximated", outcome.Disposition)
	}
	if diff := cmp.Diff([]string{approximationCode}, outcomeCodes(outcome)); diff != "" {
		t.Errorf("codes mismatch (-want +got):\n%s", diff)
	}
}

// TestRunStepWorkingDirectory covers EMITV-040's rule: working-directory is
// written only when macroRefs is empty; a classified macro placeholders the
// step (emit-gha.md 5.7).
func TestRunStepWorkingDirectory(t *testing.T) {
	pipeline := runStepPipeline(nil)
	run := pipeline.Jobs[0].Steps[0].Run
	run.WorkingDirectory = "src/app"
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := out.Fragments[0].Steps[0].Step.WorkingDirectory; got != "src/app" {
		t.Errorf("working-directory = %q, want src/app", got)
	}

	run.MacroRefs = []ir.MacroRef{{Name: "Build.SourcesDirectory"}}
	out, err = Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Outcomes[0].Disposition.Kind != "placeholder" {
		t.Errorf("disposition = %+v, want placeholder", out.Outcomes[0].Disposition)
	}
}

// TestRunStepName covers 4.1 rule 5 and 5.13: a display name different from
// the ID is written; a name containing the expression delimiter placeholders
// the step and records the field.
func TestRunStepName(t *testing.T) {
	pipeline := runStepPipeline(nil)
	step := &pipeline.Jobs[0].Steps[0]
	step.Name = "Deploy"
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := out.Fragments[0].Steps[0].Step.Name; got != "Deploy" {
		t.Errorf("name = %q, want Deploy", got)
	}

	step.Name = "deploy ${{ vars.TARGET }}"
	out, err = Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	outcome := out.Outcomes[0]
	if outcome.Disposition.Kind != "placeholder" {
		t.Fatalf("disposition = %+v, want placeholder", outcome.Disposition)
	}
	if diff := cmp.Diff([]string{expressionDelimiterCode}, outcomeCodes(outcome)); diff != "" {
		t.Errorf("codes mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]any{"field": "name"}, outcome.Diagnostics[0].Params); diff != "" {
		t.Errorf("params mismatch (-want +got):\n%s", diff)
	}
}

// TestRunStepSkipsClaimedIDs honours the dispatch contract: an earlier mapper
// keeps its outcome and the step is not mapped twice.
func TestRunStepSkipsClaimedIDs(t *testing.T) {
	pipeline := runStepPipeline(nil)
	id := QualifyID("step", "build", "s1")
	out, err := Run(pipeline, fakeMapper{concern: Checkout, ids: []string{id}}, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 1 || out.Outcomes[0].Disposition.Kind != "dropped" {
		t.Errorf("outcomes = %v, want the earlier claim only", out.Outcomes)
	}
	for _, fragment := range out.Fragments {
		if len(fragment.Steps) != 0 {
			t.Errorf("claimed step contributed a fragment: %v", fragment)
		}
	}
}

// TestRunStepFindingAttribution checks ADR 0003: the finding names the step
// node and its origin.
func TestRunStepFindingAttribution(t *testing.T) {
	source := diag.Source{Platform: "azure-pipelines", File: "azure-pipelines.yml", Line: 9, Col: 5}
	pipeline := runStepPipeline(stepEnv(macroExpr("ghost", false, false)))
	pipeline.Jobs[0].Steps[0].Origin = &ir.Origin{Source: source}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	finding := out.Outcomes[0].Diagnostics[0]
	wantID := QualifyID("step", "build", "s1")
	if finding.Resource == nil || finding.Resource.Kind != "step" || finding.Resource.Key != wantID {
		t.Errorf("resource = %+v, want step/%q", finding.Resource, wantID)
	}
	if finding.Source == nil || *finding.Source != source {
		t.Errorf("source = %+v, want %+v", finding.Source, source)
	}
}

// TestRunStepSecretCanary guards INV-04 at the mapper level: an invalid IR
// that carries a value next to a SecretRef never reaches the fragment, the
// requiredSecrets names or a diagnostic.
func TestRunStepSecretCanary(t *testing.T) {
	const canary = "s3cr3t-canary-e8-0001"
	value := ir.StringLiteral(canary)
	pipeline := runStepPipeline(stepEnv(macroExpr("db.password", true, true)))
	variable := secretVariable("db.password", ir.ScopePipeline, "")
	variable.Value = &value
	pipeline.Variables = []ir.Variable{variable}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{canary, strings.ToUpper(canary)} {
		if strings.Contains(string(encoded), form) {
			t.Errorf("mapper result carries the canary form %q", form)
		}
	}
}

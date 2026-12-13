package mapping

import (
	"context"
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
)

// loadVariableVectors loads the variable EMITV bodies of section 7.5. The
// step-env vectors (053-055, 057-058) belong to the step concern, not the
// Variables concern.
func loadVariableVectors(t *testing.T) []triggerVector {
	t.Helper()
	data, err := os.ReadFile(emitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "### 7.5 Variables, environment and secrets")
	end := strings.Index(text, "### 7.6 ")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("variable vector section not found in emit-gha.md")
	}
	wanted := map[string]bool{
		"EMITV-051": true, "EMITV-052": true, "EMITV-056": true,
		"EMITV-059": true, "EMITV-060": true,
	}
	var vectors []triggerVector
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
	if len(vectors) != len(wanted) {
		t.Fatalf("loaded %d variable vectors, want %d", len(vectors), len(wanted))
	}
	return vectors
}

// TestVariableVectors runs the variable EMITV inputs through the reader and
// the Variables mapper and compares the workflow and job env mappings against
// the normative fragments.
func TestVariableVectors(t *testing.T) {
	wantCodes := map[string][]string{
		"EMITV-056": {"TRL-CONV-0003", "TRL-CONV-0003"},
		"EMITV-060": {"TRL-VAR-0004"},
	}
	for _, vector := range loadVariableVectors(t) {
		t.Run(vector.id, func(t *testing.T) {
			parsed := parse.Source("azure-pipelines.yml", []byte(vector.ado), diag.NewCollector())
			pipeline, err := normalize.Pipeline(context.Background(), parsed, normalize.Options{
				RepositoryType: normalize.RepositoryGitHub,
			})
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			out, err := Run(pipeline, variablesMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			want := yamlNode(t, vector.gha)
			if wantWorkflow := lookupKey(want, "env"); wantWorkflow != nil {
				if wantWorkflow.Tag == "!absent" {
					if got := workflowEnvNode(out); got != nil {
						t.Errorf("workflow env present, want absent")
					}
				} else {
					compareFragment(t, workflowEnvNode(out), wantWorkflow)
				}
			}
			if wantJobs := lookupKey(want, "jobs"); wantJobs != nil {
				gotJobs := jobEnvNodes(pipeline, out)
				expected := expectedJobEnvs(wantJobs)
				if len(expected) != len(gotJobs) {
					t.Fatalf("job env count = %d, want %d", len(gotJobs), len(expected))
				}
				for index := range expected {
					if expected[index] == nil {
						if gotJobs[index] != nil {
							t.Errorf("job %d has an env mapping, want none", index)
						}
						continue
					}
					compareFragment(t, gotJobs[index], expected[index])
				}
			}
			var codes []string
			for _, outcome := range out.Outcomes {
				for _, finding := range outcome.Diagnostics {
					codes = append(codes, finding.Code)
				}
			}
			if diff := cmp.Diff(wantCodes[vector.id], codes); diff != "" {
				t.Errorf("emit-stage codes mismatch (-want +got):\n%s", diff)
			}
			if vector.id == "EMITV-060" {
				wantParams := map[string]any{"name": "A_B", "value": "two"}
				found := false
				for _, outcome := range out.Outcomes {
					for _, finding := range outcome.Diagnostics {
						if finding.Code != "TRL-VAR-0004" {
							continue
						}
						found = true
						if diff := cmp.Diff(wantParams, finding.Params); diff != "" {
							t.Errorf("TRL-VAR-0004 params mismatch (-want +got):\n%s", diff)
						}
					}
				}
				if !found {
					t.Errorf("EMITV-060: no TRL-VAR-0004 finding")
				}
			}
		})
	}
}

// workflowEnvNode assembles the workflow env the emitter renders from the
// mapper fragments, or nil when no variable contributes one.
func workflowEnvNode(out Output) *goyaml.Node {
	for _, fragment := range out.Fragments {
		for _, workflow := range fragment.Workflow {
			if len(workflow.Env) > 0 {
				return envEntriesNode(workflow.Env)
			}
		}
	}
	return nil
}

// jobEnvNodes assembles one job env mapping per IR job, in job order.
func jobEnvNodes(pipeline *ir.Pipeline, out Output) []*goyaml.Node {
	byJob := make(map[string]*goyaml.Node)
	for _, fragment := range out.Fragments {
		for _, job := range fragment.Jobs {
			if len(job.Env) > 0 {
				byJob[job.JobID] = envEntriesNode(job.Env)
			}
		}
	}
	nodes := make([]*goyaml.Node, len(pipeline.Jobs))
	for index, job := range pipeline.Jobs {
		nodes[index] = byJob[job.ID]
	}
	return nodes
}

func envEntriesNode(entries []Entry) *goyaml.Node {
	pairs := make([]model.Pair, 0, len(entries))
	for _, entry := range entries {
		pairs = append(pairs, model.Pair{Key: entry.Key, Value: entry.Value})
	}
	return model.Map(pairs...)
}

// expectedJobEnvs returns the env mapping of each expected job in order.
func expectedJobEnvs(jobs *goyaml.Node) []*goyaml.Node {
	envs := make([]*goyaml.Node, 0, len(jobs.Content)/2)
	for index := 0; index+1 < len(jobs.Content); index += 2 {
		envs = append(envs, lookupKey(jobs.Content[index+1], "env"))
	}
	return envs
}

func TestProjectVariableName(t *testing.T) {
	cases := []struct {
		name    string
		want    string
		changed bool
	}{
		{"mySimpleVar", "MYSIMPLEVAR", false},
		{"my.dotted.var", "MY_DOTTED_VAR", false},
		{"my var with spaces", "MY_VAR_WITH_SPACES", false},
		{"no", "NO", false},
		{"db-password", "DB_PASSWORD", true},
		{"9lives", "N_9LIVES", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, changed := projectVariableName(testCase.name)
			if got != testCase.want || changed != testCase.changed {
				t.Errorf("projectVariableName(%q) = %q, %v; want %q, %v",
					testCase.name, got, changed, testCase.want, testCase.changed)
			}
		})
	}
}

func TestVariableNameChangeRecordsFinding(t *testing.T) {
	pipeline := newPipeline("ci").withJob("j", "s1").build()
	pipeline.Variables = []ir.Variable{literalVariable("db-password", "x")}
	out, err := Run(pipeline, variablesMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	entry := lookupKey(workflowEnvNode(out), "DB_PASSWORD")
	if entry == nil || entry.Value != "x" {
		t.Fatalf("workflow env = %v, want DB_PASSWORD: x", workflowEnvNode(out))
	}
	outcome := findOutcome(t, out, QualifyID("variable", "pipeline:ci", "0", "db-password"))
	if outcome.Disposition.Kind != "emitted" {
		t.Errorf("disposition = %+v, want emitted", outcome.Disposition)
	}
	if len(outcome.Diagnostics) != 1 || outcome.Diagnostics[0].Code != "TRL-NAME-0001" {
		t.Errorf("diagnostics = %v, want one TRL-NAME-0001", outcome.Diagnostics)
	}
}

// TestVariableSecretsNeverEmit is the acceptance rule: a secret variable is
// left for the Secrets concern, contributes no env value and never leaks its
// canary value into a fragment.
func TestVariableSecretsNeverEmit(t *testing.T) {
	const canary = "s3cr3t-canary-e6"
	secret := &ir.SecretRef{Name: "DB_PASSWORD", Scope: ir.ScopePipeline}
	value := ir.StringLiteral(canary)
	pipeline := newPipeline("ci").withJob("j", "s1").build()
	pipeline.Variables = []ir.Variable{{
		Metadata: ir.DefaultMetadata(), Name: "DB_PASSWORD", Scope: ir.ScopePipeline,
		Secret: true, SecretRef: secret, Value: &value,
	}}
	out, err := Run(pipeline, variablesMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, fragment := range out.Fragments {
		for _, workflow := range fragment.Workflow {
			for _, entry := range workflow.Env {
				if strings.Contains(entry.Value.Value, canary) {
					t.Errorf("canary leaked into workflow env: %v", entry)
				}
			}
		}
		for _, job := range fragment.Jobs {
			for _, entry := range job.Env {
				if strings.Contains(entry.Value.Value, canary) {
					t.Errorf("canary leaked into job env: %v", entry)
				}
			}
		}
	}
	if len(out.Outcomes) != 0 {
		t.Errorf("secret variable was claimed by the Variables concern: %+v", out.Outcomes)
	}
}

// TestStageVariablesCopiedToEveryJob verifies a stage's entries land in every
// job of the stage and a job-level override replaces only that job's value.
func TestStageVariablesCopiedToEveryJob(t *testing.T) {
	stageVar := ir.StringLiteral("s")
	stageShared := ir.StringLiteral("from-stage")
	jobShared := ir.StringLiteral("from-job")
	pipeline := &ir.Pipeline{
		SchemaVersion: ir.SchemaVersion,
		ID:            "ci",
		Name:          "ci",
		Stages: []ir.Stage{{
			ID: "s1", Name: "s1", Jobs: []string{"j1", "j2"},
			Variables: []ir.Variable{
				{Metadata: ir.DefaultMetadata(), Name: "stageVar", Scope: ir.ScopeStage, Value: &stageVar},
				{Metadata: ir.DefaultMetadata(), Name: "shared", Scope: ir.ScopeStage, Value: &stageShared},
			},
		}},
		Jobs: []ir.Job{
			{ID: "j1", Name: "j1"},
			{ID: "j2", Name: "j2", Variables: []ir.Variable{
				{Metadata: ir.DefaultMetadata(), Name: "shared", Scope: ir.ScopeJob, Value: &jobShared},
			}},
		},
	}
	out, err := Run(pipeline, variablesMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	nodes := jobEnvNodes(pipeline, out)
	if len(nodes) != 2 {
		t.Fatalf("job env nodes = %d, want 2", len(nodes))
	}
	want := []map[string]string{
		{"STAGEVAR": "s", "SHARED": "from-stage"},
		{"STAGEVAR": "s", "SHARED": "from-job"},
	}
	for index, wantEnv := range want {
		for key, wantValue := range wantEnv { //trasloco:unordered-ok assertions are independent per key
			entry := lookupKey(nodes[index], key)
			if entry == nil || entry.Value != wantValue {
				t.Errorf("job %d env %s = %v, want %q", index, key, entry, wantValue)
			}
		}
	}
}

func TestVariableUnsupportedExpressions(t *testing.T) {
	macro := ir.Expr{Kind: ir.ExprMacro, Macro: &ir.MacroExpr{Name: "other"}}
	ref := ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefVariables, Path: []string{"x"}}}
	delimiter := ir.StringLiteral("${{ github.actor }}")
	deferred := ir.StringLiteral("prefix $(Build.BuildId) suffix")
	cases := []struct {
		name     string
		variable ir.Variable
		code     string
		params   map[string]any
	}{
		{"group", ir.Variable{Metadata: ir.DefaultMetadata(), Name: "shared", Scope: ir.ScopeGroup, Value: &macro}, "TRL-CONV-0003", nil},
		{"macro", variableWith("derived", macro), "TRL-CONV-0003", nil},
		{"reference", variableWith("ref", ref), "TRL-CONV-0003", nil},
		{"delimiter", variableWith("v", delimiter), "TRL-EMIT-0006", map[string]any{"field": "variable"}},
		{"deferred", variableWith("d", deferred), "TRL-CONV-0003", nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("j", "s1").build()
			pipeline.Variables = []ir.Variable{testCase.variable}
			out, err := Run(pipeline, variablesMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if workflowEnvNode(out) != nil {
				t.Errorf("dropped variable produced env: %v", workflowEnvNode(out))
			}
			outcome := out.Outcomes[0]
			if outcome.Disposition.Kind != "dropped" {
				t.Errorf("disposition = %+v, want dropped", outcome.Disposition)
			}
			if len(outcome.Diagnostics) != 1 || outcome.Diagnostics[0].Code != testCase.code {
				t.Fatalf("diagnostics = %v, want one %s", outcome.Diagnostics, testCase.code)
			}
			if diff := cmp.Diff(testCase.params, outcome.Diagnostics[0].Params); diff != "" {
				t.Errorf("params mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestVariableSkipsClaimedIDs(t *testing.T) {
	pipeline := newPipeline("ci").withJob("j", "s1").build()
	pipeline.Variables = []ir.Variable{literalVariable("FOO", "x")}
	id := QualifyID("variable", "pipeline:ci", "0", "FOO")
	out, err := Run(pipeline, fakeMapper{concern: Variables, ids: []string{id}}, variablesMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 1 || out.Outcomes[0].Disposition.Kind != "dropped" {
		t.Errorf("outcomes = %v, want the earlier claim only", out.Outcomes)
	}
	for _, fragment := range out.Fragments {
		if len(fragment.Workflow) != 0 {
			t.Errorf("claimed variable contributed a fragment: %v", fragment)
		}
	}
}

func literalVariable(name, value string) ir.Variable {
	expr := ir.StringLiteral(value)
	return ir.Variable{Metadata: ir.DefaultMetadata(), Name: name, Scope: ir.ScopePipeline, Value: &expr}
}

func variableWith(name string, expr ir.Expr) ir.Variable {
	return ir.Variable{Metadata: ir.DefaultMetadata(), Name: name, Scope: ir.ScopePipeline, Value: &expr}
}

func findOutcome(t *testing.T, out Output, id string) Outcome {
	t.Helper()
	for _, outcome := range out.Outcomes {
		if outcome.Disposition.ID == id {
			return outcome
		}
	}
	t.Fatalf("no outcome for %q", id)
	return Outcome{}
}

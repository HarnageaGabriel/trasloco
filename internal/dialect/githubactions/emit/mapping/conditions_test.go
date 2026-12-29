package mapping

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

// loadConditionVectors loads the EMITV bodies of section 7.6.
func loadConditionVectors(t *testing.T) []triggerVector {
	t.Helper()
	data, err := os.ReadFile(emitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "### 7.6 Conditions")
	end := strings.Index(text, "### 7.7 ")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("condition vector section not found in emit-gha.md")
	}
	vectors := make([]triggerVector, 0, 19)
	for _, block := range strings.Split(text[start:end], "#### EMITV-")[1:] {
		id := "EMITV-" + block[:3]
		ado := fencedBlock(t, block, "yaml ado")
		gha := fencedBlock(t, block, "yaml gha fragment")
		if ado == "" || gha == "" {
			t.Fatalf("%s: missing ado or gha body", id)
		}
		vectors = append(vectors, triggerVector{id: id, ado: ado, gha: gha})
	}
	if len(vectors) != 19 {
		t.Fatalf("loaded %d condition vectors, want 19", len(vectors))
	}
	return vectors
}

// conditionPipeline parses one vector and runs the readers' mappers plus the
// Conditions decorator; the Runners and Steps concerns own the job and step
// nodes the condition decorates.
func conditionPipeline(t *testing.T, ado string) (*ir.Pipeline, Output) {
	t.Helper()
	parsed := parse.Source("azure-pipelines.yml", []byte(ado), diag.NewCollector())
	pipeline, err := normalize.Pipeline(context.Background(), parsed, normalize.Options{
		RepositoryType: normalize.RepositoryGitHub,
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	out, err := Run(pipeline, runnersMapper{}, stepsMapper{}, conditionsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return pipeline, out
}

// conditionCodes returns every diagnostic code of one mapper run in a stable
// order.
func conditionCodes(out Output) []string {
	var codes []string
	for _, outcome := range out.Outcomes {
		for _, finding := range outcome.Diagnostics {
			codes = append(codes, finding.Code)
		}
	}
	sort.Strings(codes)
	return codes
}

// stepCondition is the condition-bearing part of one expected step.
type stepCondition struct {
	hasIf       bool
	ifValue     string
	placeholder string
}

// TestConditionStepVectors runs EMITV-061..072 (step conditions) and compares
// the `if`/placeholder keys and diagnostic codes against section 7.6.
func TestConditionStepVectors(t *testing.T) {
	wantCodes := map[string][]string{
		"EMITV-068": {"TRL-EXPR-0002"},
		"EMITV-069": {"TRL-EXPR-0002"},
		"EMITV-070": {"TRL-EXPR-0002", "TRL-EXPR-0004"},
		"EMITV-084": {"TRL-EXPR-0002", "TRL-EXPR-0002", "TRL-EXPR-0002"},
		"EMITV-087": {"TRL-EXPR-0002"},
	}
	wantIDs := map[string]bool{}
	for number := 61; number <= 72; number++ {
		wantIDs[fmt.Sprintf("EMITV-%03d", number)] = true
	}
	for number := 84; number <= 87; number++ {
		wantIDs[fmt.Sprintf("EMITV-%03d", number)] = true
	}
	for _, vector := range loadConditionVectors(t) {
		_, err := strconv.Atoi(vector.id[len("EMITV-"):])
		if err != nil || !wantIDs[vector.id] {
			continue
		}
		delete(wantIDs, vector.id)
		t.Run(vector.id, func(t *testing.T) {
			pipeline, out := conditionPipeline(t, vector.ado)
			want := expectedSteps(t, vector.gha)
			got := actualSteps(pipeline, out)
			if len(got) != len(want) {
				t.Fatalf("steps = %d, want %d", len(got), len(want))
			}
			for index := range want {
				// An empty expected mapping is the fragment wildcard of 7.1.
				if !want[index].hasIf && want[index].placeholder == "" {
					continue
				}
				if got, want := got[index], want[index]; got != want {
					t.Errorf("step %d = %+v, want %+v", index, got, want)
				}
			}
			if diff := cmp.Diff(wantCodes[vector.id], conditionCodes(out)); diff != "" {
				t.Errorf("codes mismatch (-want +got):\n%s", diff)
			}
		})
	}
	if len(wantIDs) != 0 {
		t.Fatalf("condition vectors skipped: %v", wantIDs)
	}
}

// TestConditionJobVectors runs EMITV-073..075 (job conditions). A translated
// job condition becomes the job `if`; one outside the verified subset leaves
// the job without an `if`, placeholders every step and reports the condition on
// the job, never silently dropping it.
func TestConditionJobVectors(t *testing.T) {
	wantCodes := map[string][]string{
		"EMITV-073": nil,
		"EMITV-074": {"TRL-EXPR-0002"},
		"EMITV-075": {"TRL-EXPR-0002"},
	}
	expectedJobIfs := map[string]map[string]string{
		"EMITV-073": {"b": "${{ failure() }}", "c": "${{ always() }}", "d": ""},
	}
	wantIDs := map[string]bool{"EMITV-073": true, "EMITV-074": true, "EMITV-075": true}
	for _, vector := range loadConditionVectors(t) {
		number, err := strconv.Atoi(vector.id[len("EMITV-"):])
		if err != nil || number < 73 || number > 75 {
			continue
		}
		delete(wantIDs, vector.id)
		t.Run(vector.id, func(t *testing.T) {
			pipeline, out := conditionPipeline(t, vector.ado)
			jobIfs := map[string]string{}
			for _, fragment := range out.Fragments {
				for _, job := range fragment.Jobs {
					jobIfs[job.JobID] = job.Job.If
				}
			}
			if expected, ok := expectedJobIfs[vector.id]; ok {
				for jobID, wantIf := range expected { //trasloco:unordered-ok assertions are order-independent
					if got := jobIfs[jobID]; got != wantIf {
						t.Errorf("job %q if = %q, want %q", jobID, got, wantIf)
					}
				}
				if diff := cmp.Diff(wantCodes[vector.id], conditionCodes(out)); diff != "" {
					t.Errorf("codes mismatch (-want +got):\n%s", diff)
				}
				return
			}
			// 074/075: the condition is untranslatable, so the conditioned
			// job itself is the section 2.5 job placeholder (5.4 rule 5): no
			// if and the TRL-EXPR-0002 finding on the job. The emitter then
			// reverts the step fragments inside the placeholder body
			// (issue #121), covered end to end by internal/engine.
			for _, job := range pipeline.Jobs {
				if !hasExplicitCondition(job.If) {
					continue
				}
				if got := jobIfs[job.ID]; got != "" {
					t.Errorf("job %q if = %q, want none", job.ID, got)
				}
				jobID := QualifyID("job", job.ID)
				found, placeholder, coded := false, false, false
				for _, outcome := range out.Outcomes {
					if outcome.Disposition.ID != jobID {
						continue
					}
					found = true
					placeholder = outcome.Disposition.Kind == "placeholder"
					for _, finding := range outcome.Diagnostics {
						coded = coded || finding.Code == "TRL-EXPR-0002"
					}
				}
				if !found || !placeholder {
					t.Errorf("job %q disposition is not a placeholder", job.ID)
				}
				if !coded {
					t.Errorf("job %q is missing the TRL-EXPR-0002 finding", job.ID)
				}
			}
			if diff := cmp.Diff(wantCodes[vector.id], conditionCodes(out)); diff != "" {
				t.Errorf("codes mismatch (-want +got):\n%s", diff)
			}
		})
	}
	if len(wantIDs) != 0 {
		t.Fatalf("condition vectors skipped: %v", wantIDs)
	}
}

func TestConditionStagePlaceholdersJobs(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "run").withJob("test", "run").build()
	for index := range pipeline.Jobs {
		pipeline.Jobs[index].Runner.Image = "ubuntu-22.04"
	}
	cond := ir.Cond{Expr: &ir.Expr{Kind: ir.ExprCall, Call: &ir.CallExpr{Function: ir.FunctionAlways}}}
	pipeline.Stages[0].If = &cond
	pipeline.Stages[0].Jobs = []string{"build"}
	pipeline.Stages[1].If = &ir.Cond{Expr: &ir.Expr{Kind: ir.ExprCall, Call: &ir.CallExpr{Function: ir.FunctionSuccess}}}

	out, err := Run(pipeline, runnersMapper{}, stepsMapper{}, conditionsMapper{})
	if err != nil {
		t.Fatal(err)
	}
	for _, outcome := range out.Outcomes {
		if outcome.Disposition.ID == QualifyID("job", "build") && outcome.Disposition.Kind != "placeholder" {
			t.Fatalf("build disposition = %q, want placeholder", outcome.Disposition.Kind)
		}
		if outcome.Disposition.ID == QualifyID("job", "test") && outcome.Disposition.Kind == "placeholder" {
			t.Fatalf("test disposition is placeholder for default success()")
		}
	}
}

// expectedSteps extracts the if/placeholder keys of the expected step list.
func expectedSteps(t *testing.T, gha string) []stepCondition {
	t.Helper()
	jobs := lookupKey(yamlNode(t, gha), "jobs")
	if jobs == nil {
		t.Fatal("vector output has no jobs mapping")
	}
	var steps []stepCondition
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		sequence := lookupKey(jobs.Content[i+1], "steps")
		if sequence == nil {
			t.Fatal("vector job has no steps")
		}
		for _, item := range sequence.Content {
			var condition stepCondition
			if node := lookupKey(item, "if"); node != nil && node.Tag != "!absent" {
				condition.hasIf, condition.ifValue = true, node.Value
			}
			if node := lookupKey(item, "placeholder"); node != nil {
				condition.placeholder = node.Value
			}
			steps = append(steps, condition)
		}
	}
	return steps
}

// actualSteps reads the if/placeholder keys of the step fragments in IR order.
func actualSteps(pipeline *ir.Pipeline, out Output) []stepCondition {
	fragments := map[string]StepFragment{}
	for _, fragment := range out.Fragments {
		for _, step := range fragment.Steps {
			fragments[step.JobID+"/"+step.StepID] = step
		}
	}
	var steps []stepCondition
	for _, job := range pipeline.Jobs {
		for _, step := range job.Steps {
			var condition stepCondition
			if fragment, ok := fragments[job.ID+"/"+step.ID]; ok {
				if fragment.Kind == StepPlaceholder {
					condition.placeholder = fragment.Code
				}
				if fragment.Step.If != "" {
					condition.hasIf, condition.ifValue = true, fragment.Step.If
				}
			}
			steps = append(steps, condition)
		}
	}
	return steps
}

// TestConditionRule5 covers the equality operand rules of emit-gha.md 5.10
// rule 5: a variable compared with a bool or number literal writes the literal
// as the string of its spelling, while a non-string literal on the left of a
// reference is untranslatable.
func TestConditionRule5(t *testing.T) {
	// VERIFY-06: AZ-EXPR says eq converts to numbers, contradicting the string
	// comparison it also documents; the mapper keeps the string spelling.
	cases := []struct {
		name   string
		expr   ir.Expr
		want   string
		wantOK bool
	}{
		{
			name: "variable equals bool literal",
			expr: exprCall(ir.FunctionEqual,
				exprRef("mode"), exprLit(ir.Literal{Type: ir.LiteralBool, Bool: true})),
			want:   "env.MODE == 'true'",
			wantOK: true,
		},
		{
			name: "variable equals number literal",
			expr: exprCall(ir.FunctionEqual,
				exprRef("count"), exprLit(ir.Literal{Type: ir.LiteralNumber, Number: "1"})),
			want:   "env.COUNT == '1'",
			wantOK: true,
		},
		{
			name: "string literal on the left of a reference",
			expr: exprCall(ir.FunctionEqual,
				exprLit(ir.Literal{Type: ir.LiteralString, String: "fast"}), exprRef("mode")),
			want:   "'fast' == env.MODE",
			wantOK: true,
		},
		{
			name: "number literal on the left of a reference",
			expr: exprCall(ir.FunctionEqual,
				exprLit(ir.Literal{Type: ir.LiteralNumber, Number: "1"}), exprRef("count")),
			wantOK: false,
		},
	}
	lookup := map[string]string{"mode": "MODE", "count": "COUNT"}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := renderCondition(&testCase.expr, lookup)
			if ok != testCase.wantOK || got != testCase.want {
				t.Errorf("render = (%q, %v), want (%q, %v)", got, ok, testCase.want, testCase.wantOK)
			}
		})
	}
}

// TestConditionVariableVisibility covers emit-gha.md 5.10 rule 4: a step sees
// pipeline, stage and job variables written to env, but an undeclared,
// predefined (dotted) or job-condition variable is untranslatable.
func TestConditionVariableVisibility(t *testing.T) {
	// VERIFY-05: GH-CX lists env for steps.if without saying whether a step's
	// own env entries are visible; the mapper exposes the workflow and job env
	// only, which is the part the Variables concern writes.
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Variables = []ir.Variable{{
		Name: "mode", Scope: ir.ScopePipeline,
		Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "fast"}},
	}}
	pipeline.Stages[0].Variables = []ir.Variable{{
		Name: "stage", Scope: ir.ScopeStage,
		Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "x"}},
	}}
	job := &pipeline.Jobs[0]
	job.Variables = []ir.Variable{{
		Name: "count", Scope: ir.ScopeJob, ScopeID: "build",
		Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "1"}},
	}}
	lookup := stepEnvironment(pipeline, *job)
	for name, key := range map[string]string{"mode": "MODE", "STAGE": "STAGE", "count": "COUNT"} { //trasloco:unordered-ok assertions are order-independent
		if lookup[strings.ToLower(name)] != key {
			t.Errorf("env key of %q = %q, want %q", name, lookup[strings.ToLower(name)], key)
		}
	}
	for _, name := range []string{"nosuch"} {
		ref := exprRef(name)
		if _, ok := renderVariable(ref.Ref, lookup); ok {
			t.Errorf("variable %q rendered, want untranslatable", name)
		}
	}
	for _, ref := range []*ir.RefExpr{
		{Context: ir.RefVariables, Path: []string{"Build.SourceBranch"}},
		{Context: ir.RefVariables, Path: []string{"Build", "SourceBranch"}},
	} {
		if got, ok := renderVariable(ref, lookup); !ok || got != "github.ref" {
			t.Errorf("Build.SourceBranch = (%q, %v), want (github.ref, true)", got, ok)
		}
	}
	// A job condition has no env context (GH-CX).
	if _, ok := renderVariable(exprRef("mode").Ref, nil); ok {
		t.Error("job condition rendered a variable reference")
	}
	if got, ok := renderVariable(&ir.RefExpr{Context: ir.RefVariables, Path: []string{"Build.SourceBranch"}}, nil); !ok || got != "github.ref" {
		t.Errorf("job Build.SourceBranch = (%q, %v), want (github.ref, true)", got, ok)
	}
}

// TestConditionShadowedProjection covers emit-gha.md 5.10 rule 4 with 5.9
// rule 2: when a later scope reuses a projected env key with a different
// variable name, the earlier name is no longer written to the step env, so a
// condition on it is untranslatable instead of reading the wrong value.
func TestConditionShadowedProjection(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Variables = []ir.Variable{{
		Name: "foo-bar", Scope: ir.ScopePipeline,
		Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "pipeline"}},
	}}
	job := &pipeline.Jobs[0]
	job.Variables = []ir.Variable{{
		Name: "foo_bar", Scope: ir.ScopeJob, ScopeID: "build",
		Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "job"}},
	}}

	lookup := stepEnvironment(pipeline, *job)
	if got, ok := lookup["foo_bar"]; !ok || got != "FOO_BAR" {
		t.Errorf("winning name foo_bar = %q, want env.FOO_BAR", got)
	}
	if _, ok := lookup["foo-bar"]; ok {
		t.Error("shadowed name foo-bar stayed translatable")
	}
	if _, ok := renderVariable(exprRef("foo-bar").Ref, lookup); ok {
		t.Error("condition on the shadowed projected name rendered")
	}
	if got, ok := renderVariable(exprRef("foo_bar").Ref, lookup); !ok || got != "env.FOO_BAR" {
		t.Errorf("condition on the winning projected name = (%q, %v), want env.FOO_BAR", got, ok)
	}

	// A same-scope collision keeps only the later entry (5.9 rule 2): the
	// earlier name is dropped from env, so its condition is untranslatable.
	pipeline.Variables = []ir.Variable{
		{
			Name: "a-b", Scope: ir.ScopePipeline,
			Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "first"}},
		},
		{
			Name: "a_b", Scope: ir.ScopePipeline,
			Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "second"}},
		},
	}
	job.Variables = nil
	lookup = stepEnvironment(pipeline, *job)
	if _, ok := lookup["a-b"]; ok {
		t.Error("same-scope shadowed name a-b stayed translatable")
	}
	if got, ok := lookup["a_b"]; !ok || got != "A_B" {
		t.Errorf("same-scope winning name a_b = %q, want env.A_B", got)
	}

	// A later declaration of the same name that is dropped (non-literal) still
	// changes the step-visible value in Azure, so the earlier written value
	// must not be used: the name is untranslatable, not stale.
	pipeline.Variables = []ir.Variable{{
		Name: "mode", Scope: ir.ScopePipeline,
		Value: &ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralString, String: "fast"}},
	}}
	job.Variables = []ir.Variable{{
		Name: "mode", Scope: ir.ScopeJob, ScopeID: "build",
		Value: &ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefVariables, Path: []string{"x"}}},
	}}
	lookup = stepEnvironment(pipeline, *job)
	if _, ok := lookup["mode"]; ok {
		t.Error("name whose more specific declaration is dropped stayed translatable")
	}
}

// TestConditionDefaultAndLiteral covers the default success() omission and the
// rule 6 wrapping of emit-gha.md 5.10.
func TestConditionDefaultAndLiteral(t *testing.T) {
	if hasExplicitCondition(ir.SuccessCondition(ir.PhaseRuntime)) {
		t.Error("success() treated as explicit, want the default")
	}
	always := translateCondition(&ir.Cond{Expr: &ir.Expr{
		Kind:    ir.ExprLiteral,
		Literal: &ir.Literal{Type: ir.LiteralBool, Bool: true},
	}}, nil)
	if !always.ok || always.expr != "always()" || !always.always {
		t.Errorf("true = %+v, want always()", always)
	}
	never := translateCondition(&ir.Cond{Expr: &ir.Expr{
		Kind:    ir.ExprLiteral,
		Literal: &ir.Literal{Type: ir.LiteralBool, Bool: false},
	}}, nil)
	if !never.ok || never.expr != "false" || never.always {
		t.Errorf("false = %+v, want false", never)
	}
	// A condition without a status function is pinned to always() (rule 6).
	wrappedExpr := exprCall(ir.FunctionEqual,
		exprRef("mode"), exprLit(ir.Literal{Type: ir.LiteralString, String: "fast"}))
	wrapped := translateCondition(&ir.Cond{Expr: &wrappedExpr}, map[string]string{"mode": "MODE"})
	if !wrapped.ok || wrapped.expr != "always() && (env.MODE == 'fast')" || !wrapped.always {
		t.Errorf("no-status condition = %+v", wrapped)
	}
	// A tree with a status function is emitted as is.
	status := translateCondition(ir.SuccessCondition(ir.PhaseRuntime), nil)
	if !status.ok || status.expr != "success()" || status.always {
		t.Errorf("success() = %+v, want the bare call", status)
	}
}

// TestConditionNumberSyntax covers the JSON number grammar of emit-gha.md 5.10
// rule 3: only a JSON number spelling is a valid numeric literal; any other
// strconv.ParseFloat spelling leaves the condition untranslatable.
func TestConditionNumberSyntax(t *testing.T) {
	cases := []struct {
		name   string
		number string
		wantOK bool
	}{
		{name: "zero", number: "0", wantOK: true},
		{name: "negative integer", number: "-1", wantOK: true},
		{name: "fraction", number: "1.5", wantOK: true},
		{name: "exponent", number: "1e3", wantOK: true},
		{name: "signed exponent", number: "-0.5E-2", wantOK: true},
		{name: "exact large integer", number: "9007199254740992", wantOK: true},
		{name: "unsafe large integer", number: "9007199254740993123", wantOK: false},
		{name: "leading dot", number: ".5", wantOK: false},
		{name: "leading zero", number: "01", wantOK: false},
		{name: "leading plus", number: "+5", wantOK: false},
		{name: "infinity", number: "Inf", wantOK: false},
		{name: "not a number", number: "NaN", wantOK: false},
		{name: "hex float", number: "0x1p4", wantOK: false},
		{name: "underscore", number: "1_000", wantOK: false},
		{name: "trailing dot", number: "1.", wantOK: false},
		{name: "overflow", number: "1e999", wantOK: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, ok := conditionNumber(testCase.number); ok != testCase.wantOK {
				t.Fatalf("conditionNumber(%q) = %v, want %v", testCase.number, ok, testCase.wantOK)
			}
			expr := exprLit(ir.Literal{Type: ir.LiteralNumber, Number: testCase.number})
			got, ok := renderCondition(&expr, nil)
			if ok != testCase.wantOK {
				t.Fatalf("renderCondition(%q) ok = %v, want %v", testCase.number, ok, testCase.wantOK)
			}
			if ok && got != testCase.number {
				t.Errorf("renderCondition(%q) = %q", testCase.number, got)
			}
		})
	}
	// An invalid spelling rejects the whole condition with the placeholder
	// diagnostic, exactly like any other untranslatable expression.
	bad := exprLit(ir.Literal{Type: ir.LiteralNumber, Number: ".5"})
	if got := translateCondition(&ir.Cond{Expr: &bad}, nil); got.ok || got.code != untranslatableExprCode {
		t.Errorf("invalid number condition = %+v, want %s", got, untranslatableExprCode)
	}
}

// TestConditionOpaque keeps an opaque condition a loud placeholder
// (emit-gha.md 5.10 rule 2).
func TestConditionOpaque(t *testing.T) {
	cond := &ir.Cond{Phase: ir.PhaseRuntime, Opaque: &ir.Raw{Provider: "ado", Kind: "condition", Format: "text"}}
	if got := translateCondition(cond, nil); got.ok || got.code != "TRL-EXPR-0004" {
		t.Errorf("opaque condition = %+v, want TRL-EXPR-0004", got)
	}
}

func exprRef(path string) ir.Expr {
	return ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefVariables, Path: []string{path}}}
}

func exprLit(literal ir.Literal) ir.Expr {
	return ir.Expr{Kind: ir.ExprLiteral, Literal: &literal}
}

func exprCall(function ir.Function, args ...ir.Expr) ir.Expr {
	return ir.Expr{Kind: ir.ExprCall, Call: &ir.CallExpr{Function: function, Args: args}}
}

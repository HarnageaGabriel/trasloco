package emit

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/google/go-cmp/cmp"
)

// conservationFixture is a valid INV-12 result: one emitted pipeline node with
// an output element and one placeholder job without one.
func conservationFixture() ([]requirement, []Disposition, []OutputElement) {
	requirements := []requirement{
		{ID: "job:j", Kind: "job"},
		{ID: "pipeline:ci", Kind: "pipeline"},
	}
	dispositions := []Disposition{
		{ID: "job:j", Kind: DispositionPlaceholder},
		{ID: "pipeline:ci", Kind: DispositionEmitted},
	}
	elements := []OutputElement{{Path: "ci.yml#/jobs", NodeID: "pipeline:ci"}}
	return requirements, dispositions, elements
}

// TestCheckConservationAcceptsValidResults checks the positive cases,
// including a no-file result that carries no emitted disposition.
func TestCheckConservationAcceptsValidResults(t *testing.T) {
	requirements, dispositions, elements := conservationFixture()
	if err := checkConservation(requirements, dispositions, elements, 1); err != nil {
		t.Errorf("valid result rejected: %v", err)
	}
	noFile := []Disposition{
		{ID: "job:j", Kind: DispositionPlaceholder},
		{ID: "pipeline:ci", Kind: DispositionDropped},
	}
	if err := checkConservation(requirements, noFile, nil, 0); err != nil {
		t.Errorf("valid no-file result rejected: %v", err)
	}
}

// TestUnsupportedMatrixIsExhaustive checks that every IR job feature and step
// kind the emitter can encounter has a placeholder or drop rule, and that the
// rule's code is a registered diagnostic. A new IR kind therefore cannot be
// added without a decision here (emit-gha.md 5.1).
func TestUnsupportedMatrixIsExhaustive(t *testing.T) {
	if len(jobFeatureKinds) != 8 {
		t.Errorf("job feature matrix has %d entries, want 8", len(jobFeatureKinds))
	}
	for _, feature := range jobFeatureKinds {
		assertMatrixRule(t, "job feature "+feature, jobFeatureRule(feature))
	}
	if diff := cmp.Diff(irStepKindVocabulary(t), stepKindNames(stepKinds)); diff != "" {
		t.Errorf("step kind matrix differs from internal/ir vocabulary (-ir +matrix):\n%s", diff)
	}
	for _, kind := range stepKinds {
		assertMatrixRule(t, "step kind "+string(kind), stepKindRule(kind))
	}
}

// TestStepKindMatrixMatchesWalker builds a one-step pipeline for every IR step
// kind the source declares and asserts the walker yields that step and the
// emitter reports it, so a kind the matrix misses still surfaces here
// (emit-gha.md 2.3).
func TestStepKindMatrixMatchesWalker(t *testing.T) {
	for _, name := range irStepKindVocabulary(t) {
		kind := ir.StepKind(name)
		pipeline := &ir.Pipeline{
			ID:   "ci",
			Jobs: []ir.Job{{ID: "j", Steps: []ir.Step{{ID: "s", Kind: kind}}}},
		}
		requirements := walkPipeline(pipeline)
		var found *requirement
		for index := range requirements {
			if requirements[index].Kind == "step" && requirements[index].StepKind == kind {
				found = &requirements[index]
				break
			}
		}
		if found == nil {
			t.Errorf("step kind %q: walker produced no step requirement", name)
			continue
		}
		if findings := requirementFindings(*found, outcomeContext{}); len(findings) == 0 {
			t.Errorf("step kind %q: no diagnostic, silent loss", name)
		}
	}
}

// irStepKindVocabulary derives the step-kind vocabulary from the internal/ir
// package source, so a new ir.StepKind fails the matrix test even when the
// hand-maintained list is not updated.
func irStepKindVocabulary(t *testing.T) []string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "..", "ir")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read ir package %s: %v", dir, err)
	}
	values := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		collectStepKinds(parsed, values)
	}
	names := make([]string, 0, len(values))
	for value := range values { //trasloco:unordered-ok sorted immediately after collection
		names = append(names, value)
	}
	sort.Strings(names)
	return names
}

// collectStepKinds adds every string constant declared with type StepKind,
// honoring the Go const-group rule that a spec without a type inherits the
// previous one.
func collectStepKinds(file *ast.File, values map[string]bool) {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		isStepKind := false
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if valueSpec.Type != nil {
				ident, ok := valueSpec.Type.(*ast.Ident)
				isStepKind = ok && ident.Name == "StepKind"
			}
			if !isStepKind {
				continue
			}
			for _, value := range valueSpec.Values {
				literal, ok := value.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					continue
				}
				if unquoted, err := strconv.Unquote(literal.Value); err == nil {
					values[unquoted] = true
				}
			}
		}
	}
}

// stepKindNames renders a step-kind list as its sorted string values, so the
// comparison with the source vocabulary is order-insensitive.
func stepKindNames(kinds []ir.StepKind) []string {
	names := make([]string, len(kinds))
	for index, kind := range kinds {
		names[index] = string(kind)
	}
	sort.Strings(names)
	return names
}

// TestJobFeatureMatrixMatchesWalker keeps the matrix list and the walker's
// feature detection in step: a job carrying every out-of-scope feature must
// produce exactly the matrix entries (emit-gha.md 1.2).
func TestJobFeatureMatrixMatchesWalker(t *testing.T) {
	job := ir.Job{
		Concurrency: &ir.Concurrency{},
		Container:   &ir.Container{},
		Deployment:  &ir.DeploymentIntent{},
		Matrix:      &ir.Matrix{},
		Outputs:     []ir.OutputDef{{}},
		Permissions: ir.OrderedMap[string]{{Key: "contents", Value: "read"}},
		Services:    []ir.Service{{}},
		Uses:        &ir.ReusableCall{},
	}
	if diff := cmp.Diff(jobFeatureKinds, jobFeatureNames(&job)); diff != "" {
		t.Errorf("job feature matrix differs from the walker (-matrix +walker):\n%s", diff)
	}
}

// assertMatrixRule checks one unsupported-node rule: it names a disposition
// and a diagnostic code that the registry knows.
func assertMatrixRule(t *testing.T, what string, rule featureRule) {
	t.Helper()
	if rule.kind != DispositionPlaceholder && rule.kind != DispositionDropped {
		t.Errorf("%s: kind = %q, want placeholder or dropped", what, rule.kind)
	}
	if rule.code == "" {
		t.Errorf("%s: rule has no diagnostic code", what)
		return
	}
	if _, err := diag.New(rule.code); err != nil {
		t.Errorf("%s: code %s is not registered: %v", what, rule.code, err)
	}
}

// TestUnsupportedNodesAlwaysCarryADiagnostic is the no-silent-loss fixture:
// every job feature and every step kind produces at least one finding
// attributed to that node (emit-gha.md 2.3).
func TestUnsupportedNodesAlwaysCarryADiagnostic(t *testing.T) {
	for _, feature := range jobFeatureKinds {
		assertDiagnosed(t, requirement{ID: "job:j#" + feature, Kind: "job", Feature: feature})
	}
	for _, kind := range stepKinds {
		assertDiagnosed(t, requirement{ID: "step:j/s", Kind: "step", StepKind: kind})
	}
}

// assertDiagnosed checks that requirementFindings reports the requirement and
// attributes every finding to it.
func assertDiagnosed(t *testing.T, r requirement) {
	t.Helper()
	findings := requirementFindings(r, outcomeContext{})
	if len(findings) == 0 {
		t.Errorf("%s (%s): no diagnostic, silent loss", r.ID, r.Kind)
		return
	}
	for _, finding := range findings {
		if finding.Resource == nil || finding.Resource.Key != r.ID {
			t.Errorf("%s: finding %s is not attributed to the node", r.ID, finding.Code)
		}
	}
}

// TestEveryEmitterDiagnosticCodeIsCovered walks the unsupported-node matrix and
// the node rules and asserts the union equals every diagnostic code constant
// the emit package raises (api.go).
func TestEveryEmitterDiagnosticCodeIsCovered(t *testing.T) {
	covered := make(map[string]bool)
	collect := func(findings []diag.Diagnostic) {
		for _, finding := range findings {
			covered[finding.Code] = true
		}
	}
	for _, feature := range jobFeatureKinds {
		collect(requirementFindings(requirement{ID: "job:j#" + feature, Kind: "job", Feature: feature}, outcomeContext{}))
	}
	for _, kind := range stepKinds {
		collect(requirementFindings(requirement{ID: "step:j/s", Kind: "step", StepKind: kind}, outcomeContext{}))
	}
	for _, r := range []requirement{
		{ID: "pipeline:ci", Kind: "pipeline"},
		{ID: "input:i", Kind: "input"},
		{ID: "trigger:t", Kind: "trigger", TriggerKind: ir.TriggerUpstream},
		{ID: "stage:s", Kind: "stage"},
		{ID: "variable:v", Kind: "variable"},
		{ID: "pipeline:ci#concurrency", Kind: "pipeline", Feature: "concurrency"},
	} {
		collect(requirementFindings(r, outcomeContext{}))
	}
	collect(requirementFindings(requirement{ID: "pipeline:ci", Kind: "pipeline"}, outcomeContext{note: pipelineNoteInternal}))
	collect(requirementFindings(requirement{ID: "pipeline:ci", Kind: "pipeline"}, outcomeContext{nameUnrepresentable: true}))

	for _, code := range []string{
		approximationCode,
		unsupportedConstructCode,
		manualConversionCode,
		triggerWithoutTargetCode,
		actionTaskCode,
		emitterAdjustmentCode,
		permissionWideningCode,
		expressionDelimiterCode,
		internalEmitterCode,
	} {
		if !covered[code] {
			t.Errorf("no matrix or node rule produces %s", code)
		}
	}
}

// TestCheckConservationDetectsViolations injects each INV-12 violation and
// asserts it is reported as an internal error, never dropped or panicked.
func TestCheckConservationDetectsViolations(t *testing.T) {
	for _, testCase := range []struct {
		name          string
		requirements  []requirement
		dispositions  []Disposition
		elements      []OutputElement
		fileCount     int
		wantSubstring string
	}{
		{
			name:          "duplicate requirement",
			requirements:  []requirement{{ID: "pipeline:ci"}, {ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionPlaceholder}},
			wantSubstring: "occurs 2 times",
		},
		{
			name:          "missing disposition",
			requirements:  []requirement{{ID: "pipeline:ci"}, {ID: "job:j"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionDropped}},
			wantSubstring: "has 0 dispositions",
		},
		{
			name:          "duplicate disposition",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionDropped}, {ID: "pipeline:ci", Kind: DispositionDropped}},
			wantSubstring: "has 2 dispositions",
		},
		{
			name:          "unknown disposition",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionDropped}, {ID: "job:ghost", Kind: DispositionDropped}},
			wantSubstring: "does not belong",
		},
		{
			name:          "element without disposition",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionDropped}},
			elements:      []OutputElement{{Path: "ci.yml#/jobs", NodeID: "job:ghost"}},
			wantSubstring: "has no disposition",
		},
		{
			name:          "emitted without element",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionEmitted}},
			wantSubstring: "produced no output element",
		},
		{
			name:          "no-file result keeps emitted",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionEmitted}},
			elements:      []OutputElement{{Path: "ci.yml#/jobs", NodeID: "pipeline:ci"}},
			wantSubstring: "keeps the emitted disposition",
		},
		{
			name:          "no-file result keeps elements",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionDropped}},
			elements:      []OutputElement{{Path: "ci.yml#/jobs", NodeID: "pipeline:ci"}},
			wantSubstring: "keeps 1 output elements",
		},
		{
			name:          "duplicate element path",
			requirements:  []requirement{{ID: "pipeline:ci"}},
			dispositions:  []Disposition{{ID: "pipeline:ci", Kind: DispositionEmitted}},
			elements:      []OutputElement{{Path: "ci.yml#/jobs", NodeID: "pipeline:ci"}, {Path: "ci.yml#/jobs", NodeID: "pipeline:ci"}},
			fileCount:     1,
			wantSubstring: "recorded more than once",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			err := checkConservation(testCase.requirements, testCase.dispositions, testCase.elements, testCase.fileCount)
			if err == nil {
				t.Fatal("violation was not detected")
			}
			var finding *diag.Error
			if !errors.As(err, &finding) {
				t.Fatalf("error is not a *diag.Error: %v", err)
			}
			if finding.Finding.Code != internalEmitterCode {
				t.Errorf("code = %s, want %s", finding.Finding.Code, internalEmitterCode)
			}
			if finding.Finding.Severity != diag.SeverityError {
				t.Errorf("severity = %s, want error", finding.Finding.Severity)
			}
			if !strings.Contains(finding.Finding.Message, testCase.wantSubstring) {
				t.Errorf("message %q does not contain %q", finding.Finding.Message, testCase.wantSubstring)
			}
		})
	}
}

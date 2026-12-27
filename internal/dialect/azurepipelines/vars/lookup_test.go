package vars

import (
	"testing"
)

func TestTableCompileEvaluatorUsesEffectiveCompileValues(t *testing.T) {
	table := &Table{Bindings: []Binding{{
		Name: "flavor", Effective: 0,
		top: 1, topCompile: 1,
		Candidates: []Candidate{{Name: "flavor", Value: "fast", Available: true, CompileVisible: true}},
	}}}
	value := table.CompileEvaluator().Substitute("condition-${{ variables.flavor }}")
	if value != "condition-fast" {
		t.Fatalf("substitution = %q, want condition-fast", value)
	}
}

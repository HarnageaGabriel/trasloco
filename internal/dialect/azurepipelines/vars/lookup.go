package vars

import "github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/expr"

// CompileEvaluator returns an evaluator seeded with this table's compile-visible values.
func (t *Table) CompileEvaluator() *CompileEvaluator {
	e := NewCompileEvaluator(nil)
	if t == nil {
		return e
	}
	for i := range t.Bindings {
		candidate, ok := effective(&t.Bindings[i], PhaseCompile)
		if ok && !candidate.Secret && !candidate.Unknown {
			e.Declare(candidate.Name, expr.String(candidate.Value))
		}
	}
	return e
}

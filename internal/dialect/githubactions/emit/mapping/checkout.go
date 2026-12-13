package mapping

import (
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

// Checkout mapping codes (emit-gha.md sections 5.8, 5.13, INV-03). The
// manual-conversion and expression-delimiter codes are shared with the other
// mappers of this package.
const (
	actionMissingCode = "TRL-CAT-0003"
	actionRuntimeCode = "TRL-CAT-0004"
)

// checkoutAction is the only action the M2-A emitter pins (emit-gha.md 5.8).
const checkoutAction = "actions/checkout"

// checkoutMapper maps self checkout steps to the lock-pinned actions/checkout
// (emit-gha.md section 5.8). The registry holds the zero-lock default; Dispatch
// replaces it with the mapper pinned to the caller's action lock.
type checkoutMapper struct {
	lock catalog.ActionsLock
}

// NewCheckoutMapper returns the checkout mapper pinned to lock, for Dispatch
// and for callers that inject it into Run.
func NewCheckoutMapper(lock catalog.ActionsLock) Mapper {
	return checkoutMapper{lock: lock}
}

func (checkoutMapper) Concern() Concern { return Checkout }

func (m checkoutMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	var result Result
	for _, job := range pipeline.Jobs {
		for _, step := range job.Steps {
			// A checkout step without a payload is invalid IR; it keeps the
			// emitter's not-yet-mapped placeholder outcome instead of panicking.
			if step.Kind != ir.StepCheckout || step.Checkout == nil {
				continue
			}
			id := QualifyID("step", job.ID, step.ID)
			if claimed(id) {
				continue
			}
			outcome, fragment := m.checkoutOutcome(job, step, id)
			result.Outcomes = append(result.Outcomes, outcome)
			if fragment != nil {
				result.Fragment.Steps = append(result.Fragment.Steps, *fragment)
			}
		}
	}
	return result
}

// checkoutOutcome maps one checkout step. Structural problems (another
// repository, a path, an untranslatable ref, an expression delimiter) make the
// step a placeholder before the lock is consulted: no uses line is attempted,
// so no pin finding applies (INV-03 guards the uses line only).
func (m checkoutMapper) checkoutOutcome(job ir.Job, step ir.Step, id string) (Outcome, *StepFragment) {
	checkout := step.Checkout
	var findings []diag.Diagnostic
	finding := func(code string, params map[string]any) {
		opts := []diag.Option{diag.WithResource(diag.Resource{Kind: "step", Key: id})}
		if step.Origin != nil {
			opts = append(opts, diag.WithSource(step.Origin.Source))
		}
		if params != nil {
			opts = append(opts, diag.WithParams(params))
		}
		findings = append(findings, diag.MustNew(code, opts...))
	}

	unsupported := checkout.Repository != "self" || checkout.Path != ""
	ref, writeRef := checkoutRef(checkout)
	if !writeRef && checkout.RefSource != ir.CheckoutRefSourceVersion {
		unsupported = true
	}
	if unsupported {
		finding(manualConversionCode, nil)
	}
	if writeRef && strings.Contains(ref, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "ref"})
	}
	if strings.Contains(step.Name, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	if len(findings) > 0 {
		return placeholderOutcome(id, findings), &StepFragment{
			Node: id, JobID: job.ID, StepID: step.ID,
			Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step),
		}
	}

	entry, ok := m.lockedCheckout()
	if !ok {
		finding(actionMissingCode, map[string]any{"action": checkoutAction})
		return placeholderOutcome(id, findings), &StepFragment{
			Node: id, JobID: job.ID, StepID: step.ID,
			Kind: StepPlaceholder, Code: actionMissingCode, Name: PlaceholderStepName(step),
		}
	}
	if !catalog.RuntimeAllowed(entry.RunsUsing) {
		finding(actionRuntimeCode, map[string]any{"action": entry.Name, "runtime": entry.RunsUsing})
		return placeholderOutcome(id, findings), &StepFragment{
			Node: id, JobID: job.ID, StepID: step.ID,
			Kind: StepPlaceholder, Code: actionRuntimeCode, Name: PlaceholderStepName(step),
		}
	}

	fidelity := step.Fidelity
	if !validFidelity(fidelity) {
		fidelity = diag.FidelityExact
	}
	fragment := &StepFragment{
		Node: id, JobID: job.ID, StepID: step.ID,
		Step:        model.Step{Uses: entry.Name + "@" + entry.SHA},
		UsesComment: entry.Version,
	}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	if writeRef {
		fragment.With = append(fragment.With, Entry{Node: id, Key: "ref", Value: model.String(ref)})
	}
	if checkout.FetchDepthSet {
		fragment.With = append(fragment.With, Entry{Node: id, Key: "fetch-depth", Value: model.Int(checkout.FetchDepth)})
	}
	if checkout.Submodules {
		fragment.With = append(fragment.With, Entry{Node: id, Key: "submodules", Value: model.Bool(true)})
	}
	if checkout.LFS {
		fragment.With = append(fragment.With, Entry{Node: id, Key: "lfs", Value: model.Bool(true)})
	}
	fragment.With = append(fragment.With, Entry{Node: id, Key: "persist-credentials", Value: model.Bool(checkout.PersistCredentials)})
	return Outcome{
		Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: fidelity},
	}, fragment
}

// checkoutRef applies the ref rule of emit-gha.md 5.8: sourceVersion omits
// ref regardless of the legacy literal; a literal or absent refSource writes
// a string literal. Any other expression or refSource writes nothing; the
// caller tells omission from failure by refSource. The Azure macro spelling
// is never recognized as the triggering commit.
func checkoutRef(checkout *ir.CheckoutStep) (ref string, writeRef bool) {
	switch checkout.RefSource {
	case ir.CheckoutRefSourceVersion:
		return "", false
	case ir.CheckoutRefLiteral, "":
		if checkout.Ref.Kind == ir.ExprLiteral && checkout.Ref.Literal != nil && checkout.Ref.Literal.Type == ir.LiteralString {
			return checkout.Ref.Literal.String, true
		}
	}
	return "", false
}

// lockedCheckout finds the actions/checkout pin by case-insensitive name, in
// lock slice order (INV-01).
func (m checkoutMapper) lockedCheckout() (catalog.LockedAction, bool) {
	for _, action := range m.lock.Actions {
		if strings.EqualFold(action.Name, checkoutAction) {
			return action, true
		}
	}
	return catalog.LockedAction{}, false
}

// placeholderOutcome builds the needs-manual outcome of a failed checkout.
func placeholderOutcome(id string, findings []diag.Diagnostic) Outcome {
	return Outcome{
		Disposition: Disposition{ID: id, Kind: "placeholder", Fidelity: diag.FidelityNeedsManual},
		Diagnostics: findings,
	}
}

package mapping

import (
	"strconv"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/HarnageaGabriel/trasloco/internal/naming"
)

func init() { Register(secretsMapper{}) }

// secretsMapper owns the Secrets concern (emit-gha.md 5.9 rule 5). A secret
// Variable declares no env entry (AZ-SEC); it contributes its normalized
// GitHub name to requiredSecrets with exact fidelity, so the emitter lists the
// secrets the workflow needs without ever reading a value (INV-04). The
// Variables concern leaves these nodes unclaimed for this mapper.
type secretsMapper struct{}

func (secretsMapper) Concern() Concern { return Secrets }

func (secretsMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	var result Result
	// The naming service resolves collisions and reserved names across every
	// declared secret of the pipeline, exactly as the emitter's Naming does.
	namer, namerErr := naming.New(pipeline, naming.DefaultPolicy())
	add := func(owner string, variables []ir.Variable) {
		for index, variable := range variables {
			if !variable.Secret && variable.SecretRef == nil {
				continue
			}
			id := QualifyID("variable", owner, strconv.Itoa(index), variable.Name)
			if claimed(id) {
				continue
			}
			name, ok := secretName(namer, namerErr, variable)
			if !ok {
				// A declaration the naming inventory cannot resolve stays a
				// reviewable placeholder instead of an invented name.
				result.Outcomes = append(result.Outcomes, Outcome{
					Disposition: Disposition{ID: id, Kind: "placeholder", Fidelity: diag.FidelityNeedsManual},
					Diagnostics: []diag.Diagnostic{secretFinding(variable, id, manualConversionCode)},
				})
				continue
			}
			result.Fragment.RequiredSecrets = append(result.Fragment.RequiredSecrets, name)
			outcome := Outcome{Disposition: Disposition{ID: id, Kind: "default", Fidelity: diag.FidelityExact}}
			if name != variable.SecretRef.Name {
				outcome.Diagnostics = append(outcome.Diagnostics, secretFinding(variable, id, "TRL-NAME-0001"))
			}
			result.Outcomes = append(result.Outcomes, outcome)
		}
	}
	add("pipeline:"+pipeline.ID, pipeline.Variables)
	for index := range pipeline.Stages {
		add("stage:"+pipeline.Stages[index].ID, pipeline.Stages[index].Variables)
	}
	for index := range pipeline.Jobs {
		add("job:"+pipeline.Jobs[index].ID, pipeline.Jobs[index].Variables)
	}
	return result
}

// secretName returns the normalized name of one secret Variable. A missing
// reference or an unusable naming inventory is not a name it may invent.
func secretName(namer *naming.Namer, inventoryErr error, variable ir.Variable) (string, bool) {
	if inventoryErr != nil || variable.SecretRef == nil {
		return "", false
	}
	name, err := namer.SecretName(*variable.SecretRef)
	if err != nil {
		return "", false
	}
	return name, true
}

// secretFinding builds a registered finding attributed to the variable node
// and its origin (ADR 0003), carrying identifiers only (INV-04, INV-05).
func secretFinding(variable ir.Variable, id, code string) diag.Diagnostic {
	opts := []diag.Option{diag.WithResource(diag.Resource{Kind: "variable", Key: id})}
	if variable.Origin != nil {
		opts = append(opts, diag.WithSource(variable.Origin.Source))
	}
	return diag.MustNew(code, opts...)
}

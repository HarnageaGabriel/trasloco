package mapping

import (
	"strconv"
	"strings"

	goyaml "go.yaml.in/yaml/v3"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

func init() { Register(variablesMapper{}) }

// Projection collision code (emit-gha.md 5.9 rule 2): two entries of one scope
// project to the same env name; the later value wins and the code records it.
const projectionCollisionCode = "TRL-VAR-0004"

// variablesMapper maps Pipeline, Stage and Job variables to workflow and job
// `env` (emit-gha.md section 5.9). It claims every non-secret variable node of
// those scopes; secret variables stay unclaimed so the Secrets concern owns
// them, and group imports and non-literal values are explicit drops (rules 3
// and 4). The mapper stays opt-in: callers inject it into Run; the default
// Dispatch registers it.
type variablesMapper struct{}

func (variablesMapper) Concern() Concern { return Variables }

// variableUse is one IR variable declaration plus the emitter's derived env
// key, value and dispositions. emitted is set once the use owns at least one
// rendered env entry.
type variableUse struct {
	id       string
	variable ir.Variable
	key      string
	value    *goyaml.Node
	eligible bool
	findings []diag.Diagnostic
	emitted  bool
}

func (variablesMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	var result Result
	var uses []*variableUse

	pipelineUses := buildVariableUses("pipeline:"+pipeline.ID, pipeline.Variables, claimed)
	uses = append(uses, pipelineUses...)
	workflowEnv := make([]Entry, 0, len(pipelineUses))
	for _, use := range resolveScope(pipelineUses) {
		use.emitted = true
		workflowEnv = append(workflowEnv, Entry{Node: use.id, Key: use.key, Value: use.value})
	}
	if len(workflowEnv) > 0 {
		result.Fragment.Workflow = append(result.Fragment.Workflow, WorkflowFragment{Env: workflowEnv})
	}

	stageEntries := make(map[string][]*variableUse, len(pipeline.Stages))
	for index := range pipeline.Stages {
		stage := &pipeline.Stages[index]
		stageUses := buildVariableUses("stage:"+stage.ID, stage.Variables, claimed)
		uses = append(uses, stageUses...)
		resolved := resolveScope(stageUses)
		for _, jobID := range stage.Jobs {
			stageEntries[jobID] = resolved
		}
	}

	for index := range pipeline.Jobs {
		job := &pipeline.Jobs[index]
		jobUses := buildVariableUses("job:"+job.ID, job.Variables, claimed)
		uses = append(uses, jobUses...)
		merged := mergeJobEnv(stageEntries[job.ID], resolveScope(jobUses))
		if len(merged) == 0 {
			continue
		}
		env := make([]Entry, 0, len(merged))
		for _, use := range merged {
			use.emitted = true
			env = append(env, Entry{Node: use.id, Key: use.key, Value: use.value})
		}
		result.Fragment.Jobs = append(result.Fragment.Jobs, JobFragment{
			Node: QualifyID("job", job.ID), JobID: job.ID, Env: env,
		})
	}

	for _, use := range uses {
		result.Outcomes = append(result.Outcomes, use.outcome())
	}
	return result
}

// buildVariableUses classifies the variables of one scope. Secret variables
// stay unclaimed so the Secrets concern owns them (its requiredSecrets keeps
// exact fidelity) and can never reach env. Claimed IDs are skipped so an
// earlier mapper keeps its outcome.
func buildVariableUses(owner string, variables []ir.Variable, claimed func(string) bool) []*variableUse {
	uses := make([]*variableUse, 0, len(variables))
	for index, variable := range variables {
		if variable.Secret || variable.SecretRef != nil {
			continue
		}
		id := QualifyID("variable", owner, strconv.Itoa(index), variable.Name)
		if claimed(id) {
			continue
		}
		uses = append(uses, classifyVariable(id, variable))
	}
	return uses
}

// classifyVariable decides one variable's env key and value, or its explicit
// drop. The order follows emit-gha.md 5.9: group scope first, then the literal
// eligibility of rule 3. Secrets never reach here.
func classifyVariable(id string, variable ir.Variable) *variableUse {
	use := &variableUse{id: id, variable: variable}
	if variable.Scope == ir.ScopeGroup {
		use.findings = append(use.findings, variableFinding(use, manualConversionCode, nil))
		return use
	}
	value, code, params := literalEnvValue(variable.Value)
	if code != "" {
		use.findings = append(use.findings, variableFinding(use, code, params))
		return use
	}
	key, changed := projectVariableName(variable.Name)
	use.key, use.eligible = key, true
	use.value = value
	if changed {
		use.findings = append(use.findings, variableFinding(use, "TRL-NAME-0001", nil))
	}
	return use
}

// literalEnvValue returns the env value of an eligible literal string, or the
// diagnostic that drops it. Rule 3: a literal is written only when it is a
// string without a deferred macro; the expression delimiter is never written
// (5.13).
func literalEnvValue(expr *ir.Expr) (*goyaml.Node, string, map[string]any) {
	if expr == nil || expr.Kind != ir.ExprLiteral || expr.Literal == nil || expr.Literal.Type != ir.LiteralString {
		return nil, manualConversionCode, nil
	}
	text := expr.Literal.String
	switch {
	case strings.Contains(text, "${{"):
		return nil, expressionDelimiterCode, map[string]any{"field": "variable"}
	case strings.Contains(text, "$(") || strings.Contains(text, "$["):
		return nil, manualConversionCode, nil
	}
	return model.String(text), "", nil
}

// resolveScope keeps the later value of each projected name within one scope,
// in first-occurrence order, and records the projection collision on the
// shadowed earlier entry (emit-gha.md 5.9 rule 2, EMITV-060).
func resolveScope(uses []*variableUse) []*variableUse {
	var order []*variableUse
	byKey := make(map[string]*variableUse, len(uses))
	for _, use := range uses {
		if !use.eligible {
			continue
		}
		if previous, ok := byKey[use.key]; ok {
			params := map[string]any{"name": use.key, "value": use.value.Value}
			previous.findings = append(previous.findings, variableFinding(previous, projectionCollisionCode, params))
			for index, existing := range order {
				if existing == previous {
					order[index] = use
					break
				}
			}
			byKey[use.key] = use
			continue
		}
		order = append(order, use)
		byKey[use.key] = use
	}
	return order
}

// mergeJobEnv copies the stage entries first, then applies the job entries in
// declaration order; a later key replaces the value in place without moving
// it (emit-gha.md 5.9 rule 2, EMITV-052).
func mergeJobEnv(stage, job []*variableUse) []*variableUse {
	var order []*variableUse
	index := make(map[string]int, len(stage)+len(job))
	add := func(use *variableUse) {
		if at, ok := index[use.key]; ok {
			order[at] = use
			return
		}
		index[use.key] = len(order)
		order = append(order, use)
	}
	for _, use := range stage {
		add(use)
	}
	for _, use := range job {
		add(use)
	}
	return order
}

// outcome reports exactly one disposition for the use. A literal that no scope
// renders (a projection collision or a more specific scope) is dropped.
func (use *variableUse) outcome() Outcome {
	kind := "dropped"
	fidelity := diag.FidelityNeedsManual
	if use.emitted {
		kind = "emitted"
		fidelity = variableFidelity(use.variable)
	}
	return Outcome{
		Disposition: Disposition{ID: use.id, Kind: kind, Fidelity: fidelity},
		Diagnostics: use.findings,
	}
}

func variableFidelity(variable ir.Variable) diag.Fidelity {
	if validFidelity(variable.Fidelity) {
		return variable.Fidelity
	}
	return diag.FidelityExact
}

// projectVariableName applies Azure's environment projection (emit-gha.md 5.9
// rule 1, EMITV-051): upper-case, dots and spaces to underscores. Any other
// character becomes an underscore and a leading digit gets "N_"; both record
// TRL-NAME-0001 through the bool.
func projectVariableName(name string) (string, bool) {
	var builder strings.Builder
	changed := false
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			builder.WriteRune(r)
		case r == '.' || r == ' ':
			builder.WriteByte('_')
		default:
			builder.WriteByte('_')
			changed = true
		}
	}
	projected := builder.String()
	if projected != "" && projected[0] >= '0' && projected[0] <= '9' {
		projected = "N_" + projected
		changed = true
	}
	return projected, changed
}

// variableFinding builds a registered finding attributed to the variable node
// and its origin (ADR 0003), carrying identifiers only (INV-04, INV-05).
func variableFinding(use *variableUse, code string, params map[string]any) diag.Diagnostic {
	opts := []diag.Option{diag.WithResource(diag.Resource{Kind: "variable", Key: use.id})}
	if use.variable.Origin != nil {
		opts = append(opts, diag.WithSource(use.variable.Origin.Source))
	}
	if params != nil {
		opts = append(opts, diag.WithParams(params))
	}
	return diag.MustNew(code, opts...)
}

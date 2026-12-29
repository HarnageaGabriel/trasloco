package mapping

import (
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/HarnageaGabriel/trasloco/internal/naming"
)

func init() { Register(stepsMapper{}) }

// Step mapping codes (emit-gha.md sections 5.1, 5.9, 6). The manual-conversion
// and expression-delimiter codes are shared with the other mappers.
const (
	approximationCode      = "TRL-CONV-0001"
	untranslatableExprCode = "TRL-EXPR-0002"
	refFindingCode         = "TRL-EMIT-0008"
)

// stepsMapper maps run steps to run + shell (emit-gha.md sections 5.6, 5.7)
// and their env entries (5.9 rules 3 and 5). It claims only run steps; the
// other step kinds keep the emitter's placeholder outcome. The mapper consumes
// the reader's macro classification (macroRefs) and never re-scans script or
// workingDirectory text: unclassified command substitution stays shell text.
type stepsMapper struct{ lock catalog.ActionsLock }

// NewStepsMapper returns the step mapper pinned to lock. Task actions share
// the same concern as run steps because both own complete step nodes.
func NewStepsMapper(lock catalog.ActionsLock) Mapper { return stepsMapper{lock: lock} }

func (stepsMapper) Concern() Concern { return Steps }

func (m stepsMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	// The naming service resolves the same inventory the Secrets concern uses,
	// so a step reference and its declaration share one normalized name.
	namer, namerErr := naming.New(pipeline, naming.DefaultPolicy())
	inventory := stepSecrets{
		namer:        namer,
		namerErr:     namerErr,
		declarations: secretDeclarations(pipeline),
		pipelineID:   pipeline.ID,
	}
	var result Result
	uploadNames := make(map[string]bool)
	for _, job := range pipeline.Jobs {
		for stepIndex, step := range job.Steps {
			id := QualifyID("step", job.ID, step.ID)
			if claimed(id) {
				continue
			}
			var outcome Outcome
			var fragment *StepFragment
			var required []string
			switch {
			case step.Kind == ir.StepRun && step.Run != nil:
				outcome, fragment, required = mapRunStep(inventory, job, step, id)
			case step.Kind == ir.StepAction && step.Action != nil:
				outcome, fragment = m.mapSetupAction(job, step, stepIndex, id, namer)
				if outcome.Disposition.ID == "" {
					continue
				}
				if outcome.Disposition.Kind == "emitted" && isArtifactUpload(step) {
					if name, ok := artifactUploadName(step); ok && uploadNames[name] {
						outcome, fragment = duplicateArtifactPlaceholder(job, step, id)
					} else if ok {
						uploadNames[name] = true
					}
				}
			default:
				continue
			}
			result.Outcomes = append(result.Outcomes, outcome)
			if fragment != nil {
				result.Fragment.Steps = append(result.Fragment.Steps, *fragment)
				result.Fragment.Steps = append(result.Fragment.Steps, fragment.Additional...)
				result.Fragment.RequiredSecrets = append(result.Fragment.RequiredSecrets, fragment.RequiredSecrets...)
				for _, extra := range fragment.Additional {
					result.Fragment.RequiredSecrets = append(result.Fragment.RequiredSecrets, extra.RequiredSecrets...)
				}
			}
			result.Fragment.RequiredSecrets = append(result.Fragment.RequiredSecrets, required...)
		}
	}
	return result
}

func isArtifactUpload(step ir.Step) bool {
	return step.Action != nil && strings.EqualFold(step.Action.Provider, "azure-pipelines") &&
		((strings.EqualFold(step.Action.Name, "PublishPipelineArtifact") && step.Action.Version == "1") ||
			(strings.EqualFold(step.Action.Name, "PublishBuildArtifacts") && step.Action.Version == "1"))
}

func artifactUploadName(step ir.Step) (string, bool) {
	keys := []string{"artifact", "artifactName"}
	if strings.EqualFold(step.Action.Name, "PublishBuildArtifacts") {
		keys = []string{"ArtifactName"}
	}
	value, ok := setupLiteralAliases(step.Action.With, keys...)
	if !ok && len(keys) == 1 {
		return "drop", true
	}
	return value, ok
}

func duplicateArtifactPlaceholder(job ir.Job, step ir.Step, id string) (Outcome, *StepFragment) {
	opts := []diag.Option{diag.WithResource(diag.Resource{Kind: "step", Key: id}), diag.WithParams(map[string]any{"input": "artifact name"})}
	if step.Origin != nil {
		opts = append(opts, diag.WithSource(step.Origin.Source))
	}
	finding := diag.MustNew(manualConversionCode, opts...)
	return placeholderOutcome(id, []diag.Diagnostic{finding}), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: finding.Code, Name: PlaceholderStepName(step)}
}

// mapRunStep converts one run step. Any structural problem, macro, expression
// delimiter or untranslatable env value makes the step a placeholder; the
// first finding's code names it (emit-gha.md 2.5). Secret names are collected
// only for a step that is actually emitted.
func mapRunStep(inventory stepSecrets, job ir.Job, step ir.Step, id string) (Outcome, *StepFragment, []string) {
	var findings []diag.Diagnostic
	fatal := false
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
	problem := func(code string, params map[string]any) {
		fatal = true
		finding(code, params)
	}
	placeholder := func() (Outcome, *StepFragment, []string) {
		return placeholderOutcome(id, findings), &StepFragment{
			Node: id, JobID: job.ID, StepID: step.ID,
			Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step),
		}, nil
	}

	run := *step.Run
	if len(run.Operations) > 0 {
		problem(manualConversionCode, nil)
	}
	if len(run.MacroRefs) > 0 {
		var ok bool
		run.Script, ok = matrixMacroScript(job, run)
		if !ok {
			problem(manualConversionCode, nil)
		}
	}
	if strings.Contains(run.Script, "${{") {
		problem(expressionDelimiterCode, map[string]any{"field": "script"})
	}
	if strings.Contains(step.Name, "${{") {
		problem(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	if strings.Contains(run.WorkingDirectory, "${{") {
		problem(expressionDelimiterCode, map[string]any{"field": "workingDirectory"})
	}
	shell, shellOK := githubShell(&run, job.Runner)
	if !shellOK {
		problem(manualConversionCode, nil)
	}

	env := make([]Entry, 0, step.Env.Len())
	var required []string
	emitSecret := func(key, source string) {
		name, ok := inventory.name(source)
		if !ok {
			// A reference the naming inventory cannot resolve stays a
			// reviewable placeholder instead of an invented name.
			problem(manualConversionCode, nil)
			return
		}
		env = append(env, Entry{Node: id, Key: key, Value: model.String("${{ secrets." + name + " }}")})
		required = append(required, name)
		if name != source {
			finding("TRL-NAME-0001", nil)
		}
		finding(refFindingCode, map[string]any{"secret": name})
	}
	for key, value := range step.Env.All() {
		switch value.Kind {
		case ir.ExprLiteral:
			if value.Literal == nil || value.Literal.Type != ir.LiteralString {
				problem(manualConversionCode, nil)
				continue
			}
			text := value.Literal.String
			switch {
			case strings.Contains(text, "${{"):
				problem(expressionDelimiterCode, map[string]any{"field": "env"})
			case strings.Contains(text, "$(") || strings.Contains(text, "$["):
				problem(manualConversionCode, nil)
			default:
				env = append(env, Entry{Node: id, Key: key, Value: model.String(text)})
			}
		case ir.ExprRef:
			if value.Ref == nil || value.Ref.Context != ir.RefSecrets || len(value.Ref.Path) == 0 {
				problem(untranslatableExprCode, nil)
				continue
			}
			emitSecret(key, strings.Join(value.Ref.Path, "."))
		case ir.ExprMacro:
			if value.Macro == nil || !value.Macro.Declared || !value.Macro.Secret || value.Macro.Name == "" {
				problem(manualConversionCode, nil)
				continue
			}
			emitSecret(key, value.Macro.Name)
		default:
			problem(untranslatableExprCode, nil)
		}
	}
	if fatal {
		return placeholder()
	}

	fidelity := step.Fidelity
	if !validFidelity(fidelity) {
		fidelity = diag.FidelityExact
	}
	fragment := &StepFragment{
		Node: id, JobID: job.ID, StepID: step.ID,
		Step: model.Step{Shell: shell, Run: run.Script},
		Env:  env,
	}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	if run.WorkingDirectory != "" {
		fragment.Step.WorkingDirectory = run.WorkingDirectory
	}
	if step.Retry > 0 {
		finding(approximationCode, map[string]any{"difference": "GitHub Actions has no native step retry"})
		if fidelity == diag.FidelityExact {
			fidelity = diag.FidelityApproximated
		}
	}
	return Outcome{
		Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: fidelity},
		Diagnostics: findings,
	}, fragment, required
}

func matrixMacroScript(job ir.Job, run ir.RunStep) (string, bool) {
	if job.Matrix == nil || job.Matrix.Opaque != nil || len(job.Matrix.Legs) == 0 {
		return "", false
	}
	script := run.Script
	for _, ref := range run.MacroRefs {
		if ref.Secret {
			return "", false
		}
		key := ""
		for name := range job.Matrix.Legs[0].Values.All() {
			if strings.EqualFold(name, ref.Name) {
				key = name
				break
			}
		}
		if key == "" {
			return "", false
		}
		envKey, _ := projectMatrixName(key)
		replacement := "$" + envKey
		switch run.Shell {
		case "pwsh", "powershell":
			replacement = "$env:" + envKey
		case "cmd":
			replacement = "%" + envKey + "%"
		case "bash":
		default:
			return "", false
		}
		script = strings.ReplaceAll(script, "$("+ref.Name+")", replacement)
	}
	return script, true
}

// githubShell maps the explicit IR shell to the GitHub shell value
// (emit-gha.md 5.7). False makes the step a placeholder. Missing bash options
// retain the explicit shell without inventing source flags; cmd needs a
// Windows runner when the runner OS is known.
func githubShell(run *ir.RunStep, runner ir.RunnerReq) (string, bool) {
	switch run.Shell {
	case "bash":
		if run.ShellOptions == nil {
			return "bash", true
		}
		if run.ShellOptions.Errexit && run.ShellOptions.Pipefail {
			return "bash", true
		}
		invocation := "bash --noprofile --norc"
		if run.ShellOptions.Errexit {
			invocation += " -e"
		}
		if run.ShellOptions.Pipefail {
			invocation += " -o pipefail"
		}
		return invocation + " {0}", true
	case "pwsh":
		return "pwsh", true
	case "powershell":
		return "powershell", true
	case "cmd":
		if runner.OS != "" && !strings.EqualFold(runner.OS, "windows") {
			return "", false
		}
		return "cmd", true
	default:
		return "", false
	}
}

// stepSecrets resolves step env secret references against the naming inventory
// of the Secrets concern (emit-gha.md 5.9 rule 5).
type stepSecrets struct {
	namer        *naming.Namer
	namerErr     error
	declarations []secretDeclaration
	pipelineID   string
}

// name returns the normalized GitHub name of one secret reference. A variable
// declaration goes through the Secrets concern's helper; any other resolved
// reference is looked up directly. An unusable inventory invents no name.
func (s stepSecrets) name(source string) (string, bool) {
	declaration := resolveSecretDeclaration(s.declarations, source, s.pipelineID)
	if declaration.variable != nil {
		return secretName(s.namer, s.namerErr, *declaration.variable)
	}
	if s.namerErr != nil {
		return "", false
	}
	name, err := s.namer.SecretName(declaration.ref)
	if err != nil {
		return "", false
	}
	return name, true
}

// secretDeclaration is one declared SecretRef of the pipeline, with its
// Variable when the declaration is a variable.
type secretDeclaration struct {
	ref      ir.SecretRef
	variable *ir.Variable
}

// secretDeclarations collects every SecretRef the naming inventory enumerates
// (naming.declaredSecretRefs): variables at pipeline, stage and job scope, job
// bindings, reusable-workflow secret bindings and container passwords.
func secretDeclarations(pipeline *ir.Pipeline) []secretDeclaration {
	var out []secretDeclaration
	addVariables := func(variables []ir.Variable) {
		for index := range variables {
			if variables[index].SecretRef != nil {
				out = append(out, secretDeclaration{ref: *variables[index].SecretRef, variable: &variables[index]})
			}
		}
	}
	addVariables(pipeline.Variables)
	for index := range pipeline.Stages {
		addVariables(pipeline.Stages[index].Variables)
	}
	for index := range pipeline.Jobs {
		job := &pipeline.Jobs[index]
		addVariables(job.Variables)
		for _, ref := range job.Secrets {
			out = append(out, secretDeclaration{ref: ref})
		}
		if job.Uses != nil {
			for _, ref := range job.Uses.Secrets.All() {
				out = append(out, secretDeclaration{ref: ref})
			}
		}
		addPassword := func(container *ir.Container) {
			if container != nil && container.Credentials != nil && container.Credentials.Password != nil {
				out = append(out, secretDeclaration{ref: *container.Credentials.Password})
			}
		}
		addPassword(job.Container)
		for serviceIndex := range job.Services {
			addPassword(&job.Services[serviceIndex].Container)
		}
	}
	return out
}

// resolveSecretDeclaration links a reference to its declaration when exactly
// one declaration has that name, mirroring naming.resolveSecretRef: ambiguous
// or undeclared names share one stable synthetic pipeline-scoped identity.
func resolveSecretDeclaration(declarations []secretDeclaration, name, pipelineID string) secretDeclaration {
	var found secretDeclaration
	matches := 0
	for _, declaration := range declarations {
		if strings.EqualFold(declaration.ref.Name, name) {
			found = declaration
			matches++
		}
	}
	if matches == 1 {
		return found
	}
	return secretDeclaration{ref: ir.SecretRef{Name: name, Scope: ir.ScopePipeline, ScopeID: pipelineID}}
}

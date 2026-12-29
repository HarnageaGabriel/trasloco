package mapping

import (
	"encoding/json"
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	goyaml "go.yaml.in/yaml/v3"
)

func init() { Register(runnersMapper{}) }

// Runner mapping codes (emit-gha.md sections 5.5, 5.13, 6).
const (
	aliasPinnedCode         = "TRL-CAT-0006"
	imageSubstitutedCode    = "TRL-CONV-0007"
	manualConversionCode    = "TRL-CONV-0003"
	expressionDelimiterCode = "TRL-EMIT-0006"
)

// catalogDate is the dated snapshot of the hosted image table (emit-gha.md 5.5).
const catalogDate = "2026-10-11"

// Target visibility values, spelled as emit.TargetVisibility. The mapping
// package sits below emit and cannot import it; any other value (including the
// empty string) means unknown and never unlocks a public-only label.
const (
	visibilityPublic  = "public"
	visibilityPrivate = "private"
)

// runnersMapper maps Job.runner to runs-on (emit-gha.md section 5.5). The
// registered zero value targets unknown visibility, so Dispatch never emits a
// public-only label; callers that know the visibility inject a configured
// mapper into Run.
type runnersMapper struct {
	visibility string
}

func (runnersMapper) Concern() Concern { return Runners }

func (m runnersMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	result := Result{Outcomes: make([]Outcome, 0, len(pipeline.Jobs))}
	for _, job := range pipeline.Jobs {
		id := QualifyID("job", job.ID)
		if claimed(id) {
			continue
		}
		label, ok := m.mapRunner(job.Runner)
		deployment, deploymentOK := mapDeployment(job)
		strategy, strategyEnv, strategyOK := mapStrategy(job)
		matrixID := id + "#matrix"
		var outcome Outcome
		if !ok || !strategyOK || !deploymentOK {
			// A runner, matrix or deployment guard failed: no fragment, so the
			// emitter writes the job placeholder on ubuntu-24.04 (section 2.5).
			outcome = Outcome{
				Disposition: Disposition{ID: id, Kind: "placeholder", Fidelity: diag.FidelityNeedsManual},
				Diagnostics: []diag.Diagnostic{runnerFinding(job, manualConversionCode, nil)},
			}
		} else {
			outcome = Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: label.fidelity}}
			for _, code := range label.codes {
				params := map[string]any{"label": label.label}
				if code == aliasPinnedCode {
					params["date"] = catalogDate
				}
				outcome.Diagnostics = append(outcome.Diagnostics, runnerFinding(job, code, params))
			}
			result.Fragment.Jobs = append(result.Fragment.Jobs, JobFragment{
				Node: id, JobID: job.ID, Job: model.Job{RunsOn: label.label, Environment: deployment}, Strategy: strategy, Env: strategyEnv,
			})
		}
		if job.Matrix != nil {
			if strategyOK {
				result.Outcomes = append(result.Outcomes, Outcome{Disposition: Disposition{ID: matrixID, Kind: "emitted", Fidelity: diag.FidelityExact}})
			} else {
				result.Outcomes = append(result.Outcomes, Outcome{Disposition: Disposition{ID: matrixID, Kind: "placeholder", Fidelity: diag.FidelityNeedsManual}, Diagnostics: []diag.Diagnostic{strategyFinding(job, matrixID)}})
			}
		}
		if strings.Contains(job.Name, "${{") {
			// The claim replaces the emitter's job outcome, so it must carry
			// the section 5.13 name finding itself; the emitter omits the name.
			outcome.Diagnostics = append(outcome.Diagnostics, runnerFinding(job, expressionDelimiterCode, map[string]any{"field": "name"}))
		}
		result.Outcomes = append(result.Outcomes, outcome)
	}
	return result
}

// mapDeployment maps only the deployment shape whose guards and ordering are
// preserved by a GitHub job environment. Other strategies, hooks, dynamic
// environments and non-run steps remain job placeholders.
func mapDeployment(job ir.Job) (string, bool) {
	if job.Deployment == nil {
		return "", true
	}
	deployment := job.Deployment
	if deployment.Environment == "" || strings.ContainsAny(deployment.Environment, "$[") ||
		strings.Contains(deployment.Environment, "${{") || deployment.Strategy != "runOnce" || deployment.Hook != "deploy" {
		return "", false
	}
	for _, step := range job.Steps {
		if step.Kind != ir.StepRun || step.Run == nil || len(step.Run.Operations) > 0 || len(step.Run.MacroRefs) > 0 {
			return "", false
		}
	}
	return deployment.Environment, true
}

// DeploymentSupported reports whether the emitter can preserve this
// deployment's environment and plain deploy-step ordering.
func DeploymentSupported(job ir.Job) bool {
	_, ok := mapDeployment(job)
	return ok
}

func boolPtr(value bool) *bool { return &value }

func strategyFinding(job ir.Job, id string) diag.Diagnostic {
	opts := []diag.Option{diag.WithResource(diag.Resource{Kind: "job", Key: id})}
	if job.Origin != nil {
		opts = append(opts, diag.WithSource(job.Origin.Source))
	}
	return diag.MustNew(manualConversionCode, opts...)
}

// mapStrategy renders only explicit, finite legs. Matrix values are also
// projected into job env because Azure exposes them to scripts as variables.
func mapStrategy(job ir.Job) (*model.Strategy, []Entry, bool) {
	if job.Matrix == nil {
		return nil, nil, true
	}
	matrix := job.Matrix
	if matrix.Opaque != nil || len(matrix.Legs) == 0 || matrix.Legs[0].Values.Len() == 0 || matrix.MaxParallel < 0 || !matrixMacrosSupported(job) {
		return nil, nil, false
	}
	keys := make([]string, 0, matrix.Legs[0].Values.Len())
	for key := range matrix.Legs[0].Values.All() {
		if !matrixKey(key) {
			return nil, nil, false
		}
		keys = append(keys, key)
	}
	seenEnv := map[string]bool{}
	for _, key := range keys {
		envKey, _ := projectMatrixName(key)
		if seenEnv[envKey] {
			return nil, nil, false
		}
		seenEnv[envKey] = true
	}
	include := make([]*goyaml.Node, 0, len(matrix.Legs))
	for _, leg := range matrix.Legs {
		if leg.Values.Len() != len(keys) {
			return nil, nil, false
		}
		pairs := make([]model.Pair, 0, len(keys))
		for _, key := range keys {
			value, ok := leg.Values.Get(key)
			if !ok {
				return nil, nil, false
			}
			pairs = append(pairs, model.Pair{Key: key, Value: literalNode(value)})
		}
		include = append(include, model.Map(pairs...))
	}
	strategy := &model.Strategy{FailFast: boolPtr(false), Matrix: model.Map(model.Pair{Key: "include", Value: model.Seq(include...)})}
	if matrix.MaxParallel > 0 {
		strategy.MaxParallel = matrix.MaxParallel
	}
	env := make([]Entry, 0, len(keys))
	for _, key := range keys {
		envKey, _ := projectMatrixName(key)
		env = append(env, Entry{Node: QualifyID("job", job.ID) + "#matrix", Key: envKey, Value: model.String("${{ matrix." + key + " }}")})
	}
	return strategy, env, true
}

func matrixMacrosSupported(job ir.Job) bool {
	keys := job.Matrix.Legs[0].Values
	// Only run scripts are rewritten, so a matrix macro anywhere else (inputs,
	// working directory, names, variables...) would reach GitHub unexpanded.
	rest := job
	rest.Matrix = nil
	rest.Steps = append([]ir.Step(nil), job.Steps...)
	for i := range rest.Steps {
		if rest.Steps[i].Run != nil {
			run := *rest.Steps[i].Run
			run.Script, run.MacroRefs = "", nil
			rest.Steps[i].Run = &run
		}
	}
	encoded, err := json.Marshal(rest)
	if err != nil {
		return false
	}
	text := strings.ToLower(string(encoded))
	for key := range keys.All() {
		name := strings.ToLower(key)
		if strings.Contains(text, "$("+name+")") || strings.Contains(text, `"macro":{"name":"`+name+`"`) {
			return false
		}
	}
	for _, step := range job.Steps {
		if step.Run == nil {
			continue
		}
		for _, ref := range step.Run.MacroRefs {
			found := false
			for key := range keys.All() {
				if strings.EqualFold(key, ref.Name) {
					found = true
					break
				}
			}
			if !found || ref.Secret {
				return false
			}
		}
	}
	return true
}

func matrixKey(key string) bool {
	if key == "" || !matrixKeyStart(key[0]) {
		return false
	}
	for _, r := range key[1:] {
		if !matrixKeyPart(r) {
			return false
		}
	}
	return true
}

func matrixKeyStart(r byte) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_'
}

func matrixKeyPart(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_'
}

func projectMatrixName(name string) (string, bool) {
	var b strings.Builder
	changed := false
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
			changed = true
		}
	}
	return b.String(), changed
}

func literalNode(value ir.Literal) *goyaml.Node {
	switch value.Type {
	case ir.LiteralBool:
		return model.Bool(value.Bool)
	case ir.LiteralNumber:
		return &goyaml.Node{Kind: goyaml.ScalarNode, Tag: "!!int", Value: value.Number}
	case ir.LiteralNull:
		return model.Null()
	default:
		return model.String(value.String)
	}
}

// mapRunner applies the eligibility rules of emit-gha.md 5.5 and selects the
// visibility-specific label. False means the job becomes a placeholder.
func (m runnersMapper) mapRunner(req ir.RunnerReq) (runnerLabel, bool) {
	if req.Pool != "" && !strings.EqualFold(req.Pool, "Azure Pipelines") {
		return runnerLabel{}, false
	}
	if len(req.Labels) > 0 || len(req.Demands) > 0 || (req.Arch != "" && req.Arch != "x64") {
		return runnerLabel{}, false
	}
	rule, ok := runnerTable[strings.ToLower(req.Image)]
	if !ok {
		return runnerLabel{}, false
	}
	if req.OS != "" && !strings.EqualFold(req.OS, rule.os) {
		return runnerLabel{}, false
	}
	switch m.visibility {
	case visibilityPublic:
		return rule.public, true
	case visibilityPrivate:
		return rule.private, true
	default:
		if rule.gated {
			return runnerLabel{}, false
		}
		return rule.public, true
	}
}

// runnerLabel is one visibility-specific outcome of an image table row.
type runnerLabel struct {
	label    string
	fidelity diag.Fidelity
	codes    []string
}

// runnerRule is one row of the hosted image table (emit-gha.md 5.5).
type runnerRule struct {
	os      string
	public  runnerLabel
	private runnerLabel
	// gated marks a public-only image: unknown visibility placeholders the job.
	gated bool
}

// anyVisibility builds a row whose label does not depend on visibility.
func anyVisibility(os, label string, fidelity diag.Fidelity, codes ...string) runnerRule {
	outcome := runnerLabel{label: label, fidelity: fidelity, codes: codes}
	return runnerRule{os: os, public: outcome, private: outcome}
}

// runnerTable is the dated catalog snapshot of emit-gha.md 5.5 (AZ-HOST,
// GH-RUN), keyed by lower-case Azure vmImage. Read-only after declaration;
// lookups only, never iterated (INV-01).
var runnerTable = map[string]runnerRule{
	"ubuntu-latest":  anyVisibility("linux", "ubuntu-24.04", diag.FidelityApproximated, aliasPinnedCode),
	"ubuntu-26.04":   anyVisibility("linux", "ubuntu-26.04", diag.FidelityExact),
	"ubuntu-24.04":   anyVisibility("linux", "ubuntu-24.04", diag.FidelityExact),
	"ubuntu-22.04":   anyVisibility("linux", "ubuntu-22.04", diag.FidelityExact),
	"windows-latest": anyVisibility("windows", "windows-2025", diag.FidelityApproximated, aliasPinnedCode),
	"windows-2025":   anyVisibility("windows", "windows-2025", diag.FidelityExact),
	"windows-2022":   anyVisibility("windows", "windows-2022", diag.FidelityExact),
	"windows-2025-vs2026": {
		os:      "windows",
		gated:   true,
		public:  runnerLabel{label: "windows-2025-vs2026", fidelity: diag.FidelityApproximated, codes: []string{imageSubstitutedCode}},
		private: runnerLabel{label: "windows-2025", fidelity: diag.FidelityApproximated, codes: []string{imageSubstitutedCode}},
	},
	"macos-latest": {
		os:      "macos",
		gated:   true,
		public:  runnerLabel{label: "macos-15-intel", fidelity: diag.FidelityApproximated, codes: []string{aliasPinnedCode}},
		private: runnerLabel{label: "macos-15", fidelity: diag.FidelityApproximated, codes: []string{aliasPinnedCode, imageSubstitutedCode}},
	},
	"macos-26": {
		os:      "macos",
		gated:   true,
		public:  runnerLabel{label: "macos-26-intel", fidelity: diag.FidelityExact},
		private: runnerLabel{label: "macos-26", fidelity: diag.FidelityApproximated, codes: []string{imageSubstitutedCode}},
	},
	"macos-15": {
		os:      "macos",
		gated:   true,
		public:  runnerLabel{label: "macos-15-intel", fidelity: diag.FidelityExact},
		private: runnerLabel{label: "macos-15", fidelity: diag.FidelityApproximated, codes: []string{imageSubstitutedCode}},
	},
	"macos-14": anyVisibility("macos", "macos-14", diag.FidelityApproximated, imageSubstitutedCode),
}

// runnerFinding builds a registered finding attributed to the job node and its
// origin (ADR 0003), carrying identifiers only (INV-04, INV-05).
func runnerFinding(job ir.Job, code string, params map[string]any) diag.Diagnostic {
	opts := []diag.Option{diag.WithResource(diag.Resource{Kind: "job", Key: QualifyID("job", job.ID)})}
	if job.Origin != nil {
		opts = append(opts, diag.WithSource(job.Origin.Source))
	}
	if params != nil {
		opts = append(opts, diag.WithParams(params))
	}
	return diag.MustNew(code, opts...)
}

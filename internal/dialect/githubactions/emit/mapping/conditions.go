package mapping

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

func init() { Register(conditionsMapper{}) }

// opaqueConditionCode is the diagnostic of a condition retained as opaque
// provider text (emit-gha.md 2.4, 5.10 rule 2).
const opaqueConditionCode = "TRL-EXPR-0004"

// conditionsMapper owns the Conditions concern (emit-gha.md section 5.10). The
// job and step nodes are already claimed by the Runners, Steps and Checkout
// concerns, so it never claims an ID: it writes the `if` of an emitted node
// from the verified subset of section 5.10, and replaces an emitted step with
// the section 2.5 placeholder together with a diagnostic when the condition is
// outside that subset. A job condition outside the subset makes the job itself
// the section 2.5 job placeholder, carrying the condition diagnostic (never a
// silently dropped or altered condition); the emitter reverts the step
// fragments inside it (issue #121).
type conditionsMapper struct{}

func (conditionsMapper) Concern() Concern { return Conditions }

func (conditionsMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	var result Result
	for _, stage := range pipeline.Stages {
		if !stageConditionIsExplicit(stage.If) {
			continue
		}
		// GitHub has no stage equivalent. The stage feature remains a single
		// diagnosed requirement; every job in that stage must fail closed.
		for _, jobID := range stage.Jobs {
			id := QualifyID("job", jobID)
			if claimed(id) {
				result.NodeDiagnostics = append(result.NodeDiagnostics, NodeDiagnostics{
					Node:        id,
					Placeholder: true,
				})
			}
		}
	}
	for _, job := range pipeline.Jobs {
		jobID := QualifyID("job", job.ID)
		failed := false
		if claimed(jobID) {
			failed = mapJobCondition(&result, job, jobID)
		}
		// A job condition outside the subset placeholders the whole job; do
		// not translate the step conditions on top of that.
		if !claimed(jobID) || failed {
			continue
		}
		// Workflow (pipeline), stage and job env are visible in a step `if`
		// (GH-CX, VERIFY-05); the lookup contains only names actually written.
		lookup := stepEnvironment(pipeline, job)
		for _, step := range job.Steps {
			id := QualifyID("step", job.ID, step.ID)
			if !claimed(id) {
				continue
			}
			mapStepCondition(&result, job, step, id, lookup)
		}
	}
	return result
}

func stageConditionIsExplicit(cond *ir.Cond) bool {
	if cond == nil {
		return false
	}
	if cond.Opaque != nil || cond.Expr == nil {
		return true
	}
	return cond.Expr.Kind != ir.ExprCall || cond.Expr.Call == nil ||
		cond.Expr.Call.Function != ir.FunctionSuccess || len(cond.Expr.Call.Args) != 0
}

// mapJobCondition renders the job `if` or, outside the subset, makes the job
// itself the section 2.5 placeholder with the condition finding on the job
// node. It reports whether the condition was untranslatable.
func mapJobCondition(result *Result, job ir.Job, jobID string) bool {
	if !hasExplicitCondition(job.If) {
		return false
	}
	// The env context is not available to jobs.<job_id>.if (GH-CX), so no
	// variable reference is translatable here.
	translated := translateCondition(job.If, nil)
	if !translated.ok {
		// emit-gha.md 5.4 rule 5: the affected job is the job placeholder,
		// with the condition diagnostic attached to the job (issue #121
		// reverts the step fragments inside the placeholder body).
		result.NodeDiagnostics = append(result.NodeDiagnostics, NodeDiagnostics{
			Node:        jobID,
			Diagnostics: []diag.Diagnostic{conditionFinding("job", jobID, job.Origin, translated.code)},
			Placeholder: true,
		})
		return true
	}
	result.Fragment.Jobs = append(result.Fragment.Jobs, JobFragment{
		Node: jobID, JobID: job.ID, Job: model.Job{If: conditionIf(translated.expr)},
	})
	if translated.always {
		result.NodeDiagnostics = append(result.NodeDiagnostics, NodeDiagnostics{
			Node: jobID,
			Diagnostics: []diag.Diagnostic{conditionFinding("job", jobID, job.Origin, approximationCode,
				diag.WithParams(map[string]any{"difference": alwaysDifference}))},
		})
	}
	return false
}

// mapStepCondition renders the step `if` or replaces the step by the section
// 2.5 placeholder when the condition is outside the verified subset.
func mapStepCondition(result *Result, job ir.Job, step ir.Step, id string, lookup map[string]string) {
	if !hasExplicitCondition(step.If) {
		return
	}
	translated := translateCondition(step.If, lookup)
	if !translated.ok {
		result.Fragment.Steps = append(result.Fragment.Steps, StepFragment{
			Node:   id,
			JobID:  job.ID,
			StepID: step.ID,
			Kind:   StepPlaceholder,
			Code:   translated.code,
			Name:   PlaceholderStepName(step),
		})
		result.NodeDiagnostics = append(result.NodeDiagnostics, NodeDiagnostics{
			Node:        id,
			Diagnostics: []diag.Diagnostic{conditionFinding("step", id, step.Origin, translated.code)},
		})
		return
	}
	condition := conditionIf(translated.expr)
	if dockerCredentialedStep(step) {
		condition = dockerCredentialGuard + " && (" + condition + ")"
	}
	result.Fragment.Steps = append(result.Fragment.Steps, StepFragment{
		Node: id, JobID: job.ID, StepID: step.ID,
		Step: model.Step{If: condition},
	})
}

func dockerCredentialedStep(step ir.Step) bool {
	if step.Action == nil || !strings.EqualFold(step.Action.Provider, "azure-pipelines") || !strings.EqualFold(step.Action.Name, "Docker") || step.Action.Version != "2" {
		return false
	}
	command, commandOK := step.Action.With.Get("command")
	registry, registryOK := step.Action.With.Get("containerRegistry")
	return commandOK && registryOK && command.Kind == ir.ExprLiteral && command.Literal != nil &&
		registry.Kind == ir.ExprLiteral && registry.Literal != nil && registry.Literal.Type == ir.LiteralString && registry.Literal.String != "" &&
		(command.Literal.Type == ir.LiteralString && (strings.EqualFold(command.Literal.String, "login") || strings.EqualFold(command.Literal.String, "push") || strings.EqualFold(command.Literal.String, "build") || strings.EqualFold(command.Literal.String, "buildAndPush")))
}

// alwaysDifference is the params.difference text of the job approximation of
// 5.10 rule 6. It carries no source values (INV-05).
const alwaysDifference = "GitHub's always() ignores the result of needed jobs, while Azure skips a job whose parent stage was skipped"

// hasExplicitCondition reports whether the node carries a condition other than
// the default success() (emit-gha.md 5.10 rule 1).
func hasExplicitCondition(cond *ir.Cond) bool {
	if cond == nil {
		return false
	}
	if cond.Opaque != nil || cond.Expr == nil {
		return true
	}
	call := cond.Expr.Call
	if cond.Expr.Kind == ir.ExprCall && call != nil && call.Function == ir.FunctionSuccess && len(call.Args) == 0 {
		return false
	}
	return true
}

// conditionResult is the outcome of translating one condition.
type conditionResult struct {
	// expr is the `if` expression, without the ${{ }} delimiters.
	expr string
	// always reports that the result prepends always() (5.10 rule 6), the job
	// approximation.
	always bool
	// ok is false when the condition is outside the verified subset; code then
	// names its diagnostic.
	ok   bool
	code string
}

// translateCondition builds the GitHub expression of the verified subset of
// emit-gha.md 5.10. lookup maps a step-visible variable name to its env key; it
// is nil for a job, where the env context is unavailable (GH-CX).
func translateCondition(cond *ir.Cond, lookup map[string]string) conditionResult {
	if cond.Opaque != nil {
		return conditionResult{code: opaqueConditionCode}
	}
	if cond.Expr == nil {
		return conditionResult{code: untranslatableExprCode}
	}
	rendered, ok := renderCondition(cond.Expr, lookup)
	if !ok {
		return conditionResult{code: untranslatableExprCode}
	}
	if containsStatusFunction(cond.Expr) {
		return conditionResult{expr: rendered, ok: true}
	}
	// Rule 6: Azure's implicit default is overwritten; GitHub adds success()
	// unless a status function appears, so pin always() explicitly.
	if literal := cond.Expr.Literal; cond.Expr.Kind == ir.ExprLiteral && literal != nil && literal.Type == ir.LiteralBool {
		if literal.Bool {
			return conditionResult{expr: "always()", always: true, ok: true}
		}
		return conditionResult{expr: "false", ok: true}
	}
	return conditionResult{expr: "always() && " + parenthesize(cond.Expr, rendered), always: true, ok: true}
}

// renderCondition renders one translated expression node.
func renderCondition(e *ir.Expr, lookup map[string]string) (string, bool) {
	switch e.Kind {
	case ir.ExprLiteral:
		return renderLiteral(e.Literal)
	case ir.ExprRef:
		return renderVariable(e.Ref, lookup)
	case ir.ExprCall:
		return renderCall(e.Call, lookup)
	}
	return "", false
}

// renderLiteral renders a scalar literal (emit-gha.md 5.10 rule 3).
func renderLiteral(literal *ir.Literal) (string, bool) {
	if literal == nil {
		return "", false
	}
	switch literal.Type {
	case ir.LiteralString:
		return quoteConditionString(literal.String)
	case ir.LiteralBool:
		return strconv.FormatBool(literal.Bool), true
	case ir.LiteralNumber:
		// VERIFY: a value outside the binary64 round trip has no safe decimal.
		if _, ok := conditionNumber(literal.Number); !ok {
			return "", false
		}
		return literal.Number, true
	case ir.LiteralNull:
		return "null", true
	}
	return "", false
}

// renderVariable renders a single-segment step-visible variable reference as
// env.<PROJECTED> (emit-gha.md 5.10 rule 4). A job condition (nil lookup), an
// undeclared or an unwritten variable is untranslatable; Build.SourceBranch is
// the explicit predefined exception below.
func renderVariable(ref *ir.RefExpr, lookup map[string]string) (string, bool) {
	if ref == nil || ref.Context != ir.RefVariables || len(ref.Path) == 0 {
		return "", false
	}
	// Azure's fully-qualified triggering ref is GitHub's github.ref. Accept
	// both member and indexed spellings preserved by the Azure parser.
	if strings.EqualFold(strings.Join(ref.Path, "."), "Build.SourceBranch") {
		return "github.ref", true
	}
	if lookup == nil || len(ref.Path) != 1 {
		return "", false
	}
	name := ref.Path[0]
	if strings.Contains(name, ".") {
		return "", false
	}
	key, ok := lookup[strings.ToLower(name)]
	if !ok {
		return "", false
	}
	return "env." + key, true
}

// renderCall renders one function call of the verified subset (emit-gha.md
// 5.10 rule 3). An unknown function, a status function with arguments and a
// relational or formatting function is untranslatable.
func renderCall(call *ir.CallExpr, lookup map[string]string) (string, bool) {
	if call == nil {
		return "", false
	}
	switch call.Function {
	case ir.FunctionSuccess, ir.FunctionFailure, ir.FunctionAlways, ir.FunctionCancelled:
		if len(call.Args) != 0 {
			return "", false
		}
		return statusName(call.Function) + "()", true
	case ir.FunctionAnd, ir.FunctionOr:
		if len(call.Args) < 2 {
			return "", false
		}
		operator := " && "
		if call.Function == ir.FunctionOr {
			operator = " || "
		}
		parts := make([]string, 0, len(call.Args))
		for index := range call.Args {
			arg, ok := renderConditionArg(&call.Args[index], lookup)
			if !ok {
				return "", false
			}
			parts = append(parts, arg)
		}
		return strings.Join(parts, operator), true
	case ir.FunctionNot:
		if len(call.Args) != 1 {
			return "", false
		}
		arg, ok := renderConditionArg(&call.Args[0], lookup)
		if !ok {
			return "", false
		}
		return "!" + arg, true
	case ir.FunctionEqual, ir.FunctionNotEqual:
		return renderEquality(call, lookup)
	case ir.FunctionContains, ir.FunctionStartsWith, ir.FunctionEndsWith:
		if len(call.Args) != 2 {
			return "", false
		}
		first, ok := renderConditionArg(&call.Args[0], lookup)
		if !ok {
			return "", false
		}
		second, ok := renderConditionArg(&call.Args[1], lookup)
		if !ok {
			return "", false
		}
		return callName(call.Function) + "(" + first + ", " + second + ")", true
	case ir.FunctionIn, ir.FunctionNotIn:
		return renderRefMembership(call)
	}
	return "", false
}

// renderEquality renders eq/ne with the operand rules of 5.10 rule 5: a
// variable compared with a bool or number literal writes the literal as the
// string of its spelling, and a non-string literal on the left of a reference
// is untranslatable.
func renderEquality(call *ir.CallExpr, lookup map[string]string) (string, bool) {
	if len(call.Args) != 2 {
		return "", false
	}
	left, right := &call.Args[0], &call.Args[1]
	operator := " == "
	if call.Function == ir.FunctionNotEqual {
		operator = " != "
	}
	if isLiteral(left) && !isStringLiteral(left) && isReference(right) {
		return "", false
	}
	if isReference(left) && isBoolOrNumberLiteral(right) {
		// VERIFY-06: AZ-EXPR says eq converts to numbers, contradicting the
		// string comparison Azure documents; the string spelling is the side
		// that keeps the variable compared as a string.
		literal, ok := quotedScalar(right)
		if !ok {
			return "", false
		}
		self, ok := renderCondition(left, lookup)
		if !ok {
			return "", false
		}
		return self + operator + literal, true
	}
	leftText, ok := renderConditionArg(left, lookup)
	if !ok {
		return "", false
	}
	rightText, ok := renderConditionArg(right, lookup)
	if !ok {
		return "", false
	}
	return leftText + operator + rightText, true
}

// renderRefMembership expands Azure's case-insensitive in/notIn into GitHub's
// equivalent comparisons, but only for the fully-qualified triggering ref.
func renderRefMembership(call *ir.CallExpr) (string, bool) {
	if call == nil || len(call.Args) < 2 || !isBuildSourceBranchReference(&call.Args[0]) {
		return "", false
	}
	parts := make([]string, 0, len(call.Args)-1)
	operator := " || "
	comparison := " == "
	if call.Function == ir.FunctionNotIn {
		operator = " && "
		comparison = " != "
	}
	for index := 1; index < len(call.Args); index++ {
		value := &call.Args[index]
		if !isStringLiteral(value) {
			return "", false
		}
		quoted, ok := quoteConditionString(value.Literal.String)
		if !ok {
			return "", false
		}
		parts = append(parts, "github.ref"+comparison+quoted)
	}
	return "(" + strings.Join(parts, operator) + ")", true
}

func isBuildSourceBranchReference(e *ir.Expr) bool {
	return isReference(e) && e.Ref.Context == ir.RefVariables && strings.EqualFold(strings.Join(e.Ref.Path, "."), "Build.SourceBranch")
}

// renderConditionArg renders one operand, wrapped in parentheses when it is a
// binary operator expression (emit-gha.md 5.10 rule 3, P(x)).
func renderConditionArg(e *ir.Expr, lookup map[string]string) (string, bool) {
	rendered, ok := renderCondition(e, lookup)
	if !ok {
		return "", false
	}
	return parenthesize(e, rendered), true
}

// parenthesize wraps a binary operator expression in parentheses; calls,
// references, literals and the unary ! are returned unchanged.
func parenthesize(e *ir.Expr, rendered string) string {
	if isBinary(e) {
		return "(" + rendered + ")"
	}
	return rendered
}

// isBinary reports whether e renders as one of the binary operators &&, ||,
// == or != (emit-gha.md 5.10 rule 3).
func isBinary(e *ir.Expr) bool {
	if e == nil || e.Kind != ir.ExprCall || e.Call == nil {
		return false
	}
	switch e.Call.Function {
	case ir.FunctionAnd, ir.FunctionOr, ir.FunctionEqual, ir.FunctionNotEqual:
		return true
	}
	return false
}

// statusName is the GitHub spelling of a status function (emit-gha.md 5.10).
func statusName(function ir.Function) string {
	switch function {
	case ir.FunctionSuccess:
		return "success"
	case ir.FunctionFailure:
		return "failure"
	case ir.FunctionAlways:
		return "always"
	}
	return "cancelled"
}

// callName is the shared function name of the string predicates.
func callName(function ir.Function) string {
	switch function {
	case ir.FunctionStartsWith:
		return "startsWith"
	case ir.FunctionEndsWith:
		return "endsWith"
	}
	return "contains"
}

// containsStatusFunction reports whether the tree holds a status function; if
// it does, GitHub keeps its implicit success() and no always() is prepended
// (emit-gha.md 5.10 rule 6).
func containsStatusFunction(e *ir.Expr) bool {
	if e == nil || e.Kind != ir.ExprCall || e.Call == nil {
		return false
	}
	switch e.Call.Function {
	case ir.FunctionSuccess, ir.FunctionFailure, ir.FunctionAlways, ir.FunctionCancelled:
		return true
	}
	for index := range e.Call.Args {
		if containsStatusFunction(&e.Call.Args[index]) {
			return true
		}
	}
	return false
}

// quoteConditionString renders a string literal as a single-quoted GitHub
// scalar. A control character, the expression delimiter or an Azure macro is
// untranslatable (emit-gha.md 5.10 rule 3, INV-05).
func quoteConditionString(text string) (string, bool) {
	if strings.Contains(text, "${{") || strings.Contains(text, "$(") || strings.Contains(text, "$[") {
		return "", false
	}
	for _, r := range text {
		if r < 0x20 || r == 0x7F {
			return "", false
		}
	}
	return "'" + strings.ReplaceAll(text, "'", "''") + "'", true
}

// quotedScalar renders a bool or number literal as the quoted string of its
// spelling (emit-gha.md 5.10 rule 5).
func quotedScalar(e *ir.Expr) (string, bool) {
	if e == nil || e.Kind != ir.ExprLiteral || e.Literal == nil {
		return "", false
	}
	switch e.Literal.Type {
	case ir.LiteralBool:
		return "'" + strconv.FormatBool(e.Literal.Bool) + "'", true
	case ir.LiteralNumber:
		if _, ok := conditionNumber(e.Literal.Number); !ok {
			return "", false
		}
		return "'" + e.Literal.Number + "'", true
	}
	return "", false
}

// jsonNumber matches the JSON number grammar, the only spelling GitHub accepts
// as a numeric literal (emit-gha.md 5.10 rule 3).
var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// conditionNumber reports whether a number literal is valid JSON number syntax
// and survives a binary64 round trip (emit-gha.md 5.10 rule 3): the shortest
// decimal of the parsed value denotes the same number. An integer or decimal
// that the conversion changes, such as 9007199254740993123, is rejected so the
// emitted condition keeps its value.
func conditionNumber(text string) (string, bool) {
	if !jsonNumber.MatchString(text) {
		return "", false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return "", false
	}
	source, ok := new(big.Rat).SetString(text)
	if !ok {
		return "", false
	}
	round, ok := new(big.Rat).SetString(strconv.FormatFloat(value, 'f', -1, 64))
	if !ok || source.Cmp(round) != 0 {
		return "", false
	}
	return text, true
}

// isLiteral, isStringLiteral, isReference and isBoolOrNumberLiteral classify
// one operand of an equality (emit-gha.md 5.10 rule 5).
func isLiteral(e *ir.Expr) bool { return e != nil && e.Kind == ir.ExprLiteral && e.Literal != nil }

func isStringLiteral(e *ir.Expr) bool {
	return isLiteral(e) && e.Literal.Type == ir.LiteralString
}

func isReference(e *ir.Expr) bool { return e != nil && e.Kind == ir.ExprRef && e.Ref != nil }

func isBoolOrNumberLiteral(e *ir.Expr) bool {
	return isLiteral(e) && (e.Literal.Type == ir.LiteralBool || e.Literal.Type == ir.LiteralNumber)
}

// stepEnvironment maps every variable name a step sees to its projected env
// key. It mirrors the Variables concern (emit-gha.md 5.9): pipeline variables
// become workflow env, stage and job variables become job env, and a later job
// entry wins a projected key so a name shadowed across scopes is not used in a
// translated condition.
func stepEnvironment(pipeline *ir.Pipeline, job ir.Job) map[string]string {
	never := func(string) bool { return false }
	pipelineUses := buildVariableUses("pipeline:"+pipeline.ID, pipeline.Variables, never)
	stageID, stageVars := jobStage(pipeline, job.ID)
	stageUses := buildVariableUses("stage:"+stageID, stageVars, never)
	jobUses := buildVariableUses("job:"+job.ID, job.Variables, never)

	// latest is the most specific declaration of each name, emitted or not. A
	// name whose winning declaration is not written to env (dropped by 5.9
	// rule 3) still changes the step-visible value in Azure, so it must stay
	// untranslatable even when an earlier declaration was written.
	latest := make(map[string]*variableUse)
	record := func(uses []*variableUse) {
		for _, use := range uses {
			latest[strings.ToLower(use.variable.Name)] = use
		}
	}
	record(pipelineUses)
	record(stageUses)
	record(jobUses)

	// keyOwner is the declaration that actually holds each projected env key.
	keyOwner := make(map[string]*variableUse)
	apply := func(uses []*variableUse) {
		for _, use := range uses {
			keyOwner[use.key] = use
		}
	}
	apply(resolveScope(pipelineUses))
	apply(mergeJobEnv(resolveScope(stageUses), resolveScope(jobUses)))

	// A name is translatable only when the declaration holding its key is also
	// its most specific declaration; otherwise env reads a different value.
	names := make(map[string]string, len(keyOwner))
	for key, use := range keyOwner { //trasloco:unordered-ok lookup map, one key per projected name
		name := strings.ToLower(use.variable.Name)
		if latest[name] == use {
			names[name] = key
		}
	}
	return names
}

// jobStage returns the ID and variables of the stage that holds the job.
func jobStage(pipeline *ir.Pipeline, jobID string) (string, []ir.Variable) {
	for index := range pipeline.Stages {
		for _, member := range pipeline.Stages[index].Jobs {
			if member == jobID {
				return pipeline.Stages[index].ID, pipeline.Stages[index].Variables
			}
		}
	}
	return "", nil
}

// conditionIf wraps a translated expression in the ${{ }} delimiters of the
// emitted `if` scalar (emit-gha.md 5.10; the writer does not add them).
func conditionIf(expr string) string { return "${{ " + expr + " }}" }

// conditionFinding builds a registered finding attributed to the decorated node
// and its origin (ADR 0003), carrying identifiers only (INV-04, INV-05).
func conditionFinding(kind, id string, origin *ir.Origin, code string, options ...diag.Option) diag.Diagnostic {
	opts := []diag.Option{diag.WithResource(diag.Resource{Kind: kind, Key: id})}
	if origin != nil {
		opts = append(opts, diag.WithSource(origin.Source))
	}
	opts = append(opts, options...)
	return diag.MustNew(code, opts...)
}

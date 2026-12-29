package mapping

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/HarnageaGabriel/trasloco/internal/naming"
)

const (
	setupNodeAction        = "actions/setup-node"
	setupPythonAction      = "actions/setup-python"
	setupDotnetAction      = "actions/setup-dotnet"
	cacheAction            = "actions/cache"
	uploadArtifactAction   = "actions/upload-artifact"
	downloadArtifactAction = "actions/download-artifact"
)

// mapSetupAction recognizes the two Azure version setup tasks whose supported
// inputs have directly equivalent setup-action fields. Every other task input
// deliberately remains a placeholder: dropping it could change downloads or
// the selected runtime.
func (m stepsMapper) mapSetupAction(job ir.Job, step ir.Step, stepIndex int, id string, namer *naming.Namer) (Outcome, *StepFragment) {
	if outcome, fragment, recognized := m.mapCacheAction(job, step, id); recognized {
		return outcome, fragment
	}
	if outcome, fragment, recognized := m.mapArtifactAction(job, step, id); recognized {
		return outcome, fragment
	}
	if outcome, fragment, recognized := m.mapDotnetAction(job, step, id); recognized {
		return outcome, fragment
	}
	if outcome, fragment, recognized := m.mapNuGetAction(job, step, id); recognized {
		return outcome, fragment
	}
	if outcome, fragment, recognized := m.mapDockerAction(job, step, stepIndex, id, namer); recognized {
		return outcome, fragment
	}
	action := step.Action
	target, versionKey, supported := "", "", map[string]string(nil)
	switch {
	case strings.EqualFold(action.Provider, "azure-pipelines") && strings.EqualFold(action.Name, "NodeTool") && action.Version == "0":
		target, versionKey = setupNodeAction, "node-version"
		supported = map[string]string{"versionSpec": versionKey, "checkLatest": "check-latest"}
	case strings.EqualFold(action.Provider, "azure-pipelines") && strings.EqualFold(action.Name, "UsePythonVersion") && action.Version == "0":
		target, versionKey = setupPythonAction, "python-version"
		supported = map[string]string{"versionSpec": versionKey, "allowUnstable": "allow-prereleases", "architecture": "architecture"}
	default:
		return Outcome{}, nil
	}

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
	placeholder := func() (Outcome, *StepFragment) {
		if len(findings) == 0 {
			finding(manualConversionCode, nil)
		}
		return placeholderOutcome(id, findings), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step)}
	}

	version, ok := action.With.Get("versionSpec")
	if !ok || !setupVersion(version) {
		finding(manualConversionCode, nil)
		return placeholder()
	}
	for input := range action.With.All() {
		if _, ok := supported[input]; !ok {
			finding(manualConversionCode, map[string]any{"input": input})
		}
	}
	if strings.Contains(step.Name, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	if len(findings) > 0 {
		return placeholder()
	}
	entry, ok := lockedAction(m.lock, target)
	if !ok {
		finding(actionMissingCode, map[string]any{"action": target})
		return placeholder()
	}
	if !catalog.RuntimeAllowed(entry.RunsUsing) {
		finding(actionRuntimeCode, map[string]any{"action": entry.Name, "runtime": entry.RunsUsing})
		return placeholder()
	}

	with := []Entry{{Node: id, Key: versionKey, Value: model.String(version.Literal.String)}}
	for _, input := range []string{"checkLatest", "allowUnstable", "architecture"} {
		value, present := action.With.Get(input)
		if !present {
			continue
		}
		text, valid := setupLiteral(value)
		if !valid {
			finding(manualConversionCode, nil)
			return placeholder()
		}
		key := supported[input]
		if input != "architecture" && text != "true" && text != "false" {
			finding(manualConversionCode, map[string]any{"input": input})
			return placeholder()
		}
		if input == "architecture" {
			with = append(with, Entry{Node: id, Key: key, Value: model.String(text)})
			continue
		}
		with = append(with, Entry{Node: id, Key: key, Value: model.Bool(text == "true")})
	}
	fidelity := step.Fidelity
	if !validFidelity(fidelity) {
		fidelity = diag.FidelityExact
	}
	fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Uses: entry.Name + "@" + entry.SHA}, UsesComment: entry.Version, With: with}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: fidelity}}, fragment
}

func (m stepsMapper) mapCacheAction(job ir.Job, step ir.Step, id string) (Outcome, *StepFragment, bool) {
	action := step.Action
	if !strings.EqualFold(action.Provider, "azure-pipelines") || !strings.EqualFold(action.Name, "Cache") || action.Version != "2" {
		return Outcome{}, nil, false
	}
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
	placeholder := func() (Outcome, *StepFragment, bool) {
		if len(findings) == 0 {
			finding(manualConversionCode, nil)
		}
		return placeholderOutcome(id, findings), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step)}, true
	}
	for input := range action.With.All() {
		if input != "key" && input != "path" && input != "restoreKeys" {
			finding(manualConversionCode, map[string]any{"input": input})
		}
	}
	key, keyOK := cacheInput(action.With, "key")
	path, pathOK := cacheInput(action.With, "path")
	if !keyOK || !pathOK {
		finding(manualConversionCode, nil)
	}
	keyText, keyValid := cacheKey(key, true)
	if !keyValid {
		finding(manualConversionCode, map[string]any{"input": "key"})
	}
	if !cachePath(path) {
		finding(manualConversionCode, map[string]any{"input": "path"})
	}
	restoreText := ""
	if restore, present := action.With.Get("restoreKeys"); present {
		text, ok := cacheLiteral(restore)
		if !ok {
			finding(manualConversionCode, map[string]any{"input": "restoreKeys"})
		} else {
			lines := strings.Split(text, "\n")
			if len(lines) > 1 && lines[len(lines)-1] == "" {
				lines = lines[:len(lines)-1]
			}
			converted := make([]string, len(lines))
			for i, line := range lines {
				converted[i], ok = cacheKey(line, false)
				if !ok {
					finding(manualConversionCode, map[string]any{"input": "restoreKeys"})
					break
				}
			}
			if len(findings) == 0 {
				restoreText = strings.Join(converted, "\n")
			}
		}
	}
	if len(findings) > 0 {
		return placeholder()
	}
	entry, ok := lockedAction(m.lock, cacheAction)
	if !ok {
		finding(actionMissingCode, map[string]any{"action": cacheAction})
		return placeholder()
	}
	if !catalog.RuntimeAllowed(entry.RunsUsing) {
		finding(actionRuntimeCode, map[string]any{"action": entry.Name, "runtime": entry.RunsUsing})
		return placeholder()
	}
	with := []Entry{{Node: id, Key: "key", Value: model.String(keyText)}, {Node: id, Key: "path", Value: model.String(path)}}
	if restoreText != "" {
		with = append(with, Entry{Node: id, Key: "restore-keys", Value: model.String(restoreText)})
	}
	finding(approximationCode, map[string]any{"difference": "GitHub cache scope and restore behavior differ from Azure Pipelines"})
	fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Uses: entry.Name + "@" + entry.SHA}, UsesComment: entry.Version, With: with}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: diag.FidelityApproximated}, Diagnostics: findings}, fragment, true
}

func cacheInput(inputs ir.OrderedMap[ir.Expr], key string) (string, bool) {
	expr, ok := inputs.Get(key)
	if !ok {
		return "", false
	}
	return cacheLiteral(expr)
}

func cacheLiteral(expr ir.Expr) (string, bool) {
	if expr.Kind != ir.ExprLiteral || expr.Literal == nil || expr.Literal.Type != ir.LiteralString {
		return "", false
	}
	return expr.Literal.String, true
}

func cacheSafe(value string, pattern bool) bool {
	if value == "" || strings.HasPrefix(value, "..") || strings.HasPrefix(value, "!") || strings.ContainsAny(value, "$'\"{}\r\n") {
		return false
	}
	safe := "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-."
	if pattern {
		safe += "/*"
	}
	return strings.Trim(value, safe) == ""
}

func cacheKey(value string, patterns bool) (string, bool) {
	parts := strings.Split(value, "|")
	out := make([]string, 0, len(parts))
	for _, raw := range parts {
		segment := strings.TrimSpace(raw)
		if segment == "" {
			if !patterns && len(out) > 0 && strings.TrimSpace(raw) == "" {
				return strings.Join(out, "-") + "-", true
			}
			return "", false
		}
		quoted := strings.HasPrefix(segment, "\"") || strings.HasSuffix(segment, "\"")
		if quoted {
			if len(segment) < 2 || !strings.HasPrefix(segment, "\"") || !strings.HasSuffix(segment, "\"") {
				return "", false
			}
			segment = segment[1 : len(segment)-1]
			if segment == "" {
				return "", false
			}
		}
		if segment == "$(Agent.OS)" {
			out = append(out, "${{ runner.os }}")
			continue
		}
		if quoted {
			if !cacheSafe(segment, false) {
				return "", false
			}
			out = append(out, segment)
			continue
		}
		if !quoted && !strings.ContainsAny(segment, "/.*") {
			if !cacheSafe(segment, false) {
				return "", false
			}
			out = append(out, segment)
			continue
		}
		if !patterns {
			return "", false
		}
		patternsList := strings.Split(segment, ",")
		for i := range patternsList {
			patternsList[i] = strings.TrimSpace(patternsList[i])
			// A leading "!" excludes files, in Azure and in hashFiles alike; the
			// first pattern must include something.
			glob := patternsList[i]
			if i > 0 {
				glob = strings.TrimPrefix(glob, "!")
			}
			if !cacheSafe(glob, true) {
				return "", false
			}
		}
		out = append(out, "${{ hashFiles('"+strings.Join(patternsList, "', '")+"') }}")
	}
	return strings.Join(out, "-"), len(out) > 0
}

func cachePath(value string) bool {
	return value != "" && !strings.HasPrefix(value, "$(Pipeline.Workspace)/") && plainRelativePath(value) && cacheSafe(value, true)
}

// mapDotnetAction maps the small subset whose Azure task defaults and command
// line can be preserved without interpolation or shell parsing. In particular,
// the task's project globs, test-result publishing and publish mutations are
// never silently substituted with GitHub behaviour.
func (m stepsMapper) mapDotnetAction(job ir.Job, step ir.Step, id string) (Outcome, *StepFragment, bool) {
	action := step.Action
	if !strings.EqualFold(action.Provider, "azure-pipelines") {
		return Outcome{}, nil, false
	}
	isSetup := strings.EqualFold(action.Name, "UseDotNet") && action.Version == "2"
	isCLI := strings.EqualFold(action.Name, "DotNetCoreCLI") && action.Version == "2"
	if !isSetup && !isCLI {
		return Outcome{}, nil, false
	}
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
	placeholder := func() (Outcome, *StepFragment, bool) {
		if len(findings) == 0 {
			finding(manualConversionCode, nil)
		}
		return placeholderOutcome(id, findings), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step)}, true
	}
	if strings.Contains(step.Name, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	if isSetup {
		allowed := map[string]bool{"packageType": true, "version": true}
		for input := range action.With.All() {
			if !allowed[input] {
				finding(manualConversionCode, map[string]any{"input": input})
			}
		}
		if packageType, present := action.With.Get("packageType"); present {
			text, valid := setupLiteral(packageType)
			if !valid || !strings.EqualFold(text, "sdk") {
				finding(manualConversionCode, map[string]any{"input": "packageType"})
			}
		}
		version, present := action.With.Get("version")
		if !present || !setupVersion(version) {
			finding(manualConversionCode, map[string]any{"input": "version"})
		}
		if len(findings) > 0 {
			return placeholder()
		}
		entry, ok := lockedAction(m.lock, setupDotnetAction)
		if !ok {
			finding(actionMissingCode, map[string]any{"action": setupDotnetAction})
			return placeholder()
		}
		if !catalog.RuntimeAllowed(entry.RunsUsing) {
			finding(actionRuntimeCode, map[string]any{"action": entry.Name, "runtime": entry.RunsUsing})
			return placeholder()
		}
		versionText, _ := setupLiteral(version)
		fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Uses: entry.Name + "@" + entry.SHA}, UsesComment: entry.Version, With: []Entry{{Node: id, Key: "dotnet-version", Value: model.String(versionText)}}}
		if step.Name != step.ID {
			fragment.Step.Name = step.Name
		}
		return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: diag.FidelityExact}}, fragment, true
	}

	allowed := map[string]bool{"command": true, "projects": true, "arguments": true, "publishWebProjects": true, "publishTestResults": true, "zipAfterPublish": true, "modifyOutputPath": true}
	for input := range action.With.All() {
		if !allowed[input] {
			finding(manualConversionCode, map[string]any{"input": input})
		}
	}
	command, commandOK := setupLiteralAliases(action.With, "command")
	if !commandOK || !dotnetCommand(command) {
		finding(manualConversionCode, map[string]any{"input": "command"})
	}
	project, projectOK := setupLiteralAliases(action.With, "projects")
	if !projectOK || !dotnetProject(project) {
		finding(manualConversionCode, map[string]any{"input": "projects"})
	}
	if arguments, present := action.With.Get("arguments"); present {
		text, valid := setupLiteral(arguments)
		if !valid || !safeDotnetArguments(text) {
			finding(manualConversionCode, map[string]any{"input": "arguments"})
		}
	}
	if command == "test" && !dotnetBoolean(action.With, "publishTestResults", "false") {
		finding(manualConversionCode, map[string]any{"input": "publishTestResults"})
	}
	if command == "publish" {
		for _, input := range []string{"publishWebProjects", "zipAfterPublish", "modifyOutputPath"} {
			if !dotnetBoolean(action.With, input, "false") {
				finding(manualConversionCode, map[string]any{"input": input})
			}
		}
	}
	if len(findings) > 0 {
		return placeholder()
	}
	parts := []string{"dotnet", command, project}
	if arguments, present := action.With.Get("arguments"); present {
		text, _ := setupLiteral(arguments)
		if text != "" {
			parts = append(parts, text)
		}
	}
	fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Shell: "bash", Run: strings.Join(parts, " ")}}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: diag.FidelityExact}}, fragment, true
}

func dotnetCommand(command string) bool {
	switch command {
	case "restore", "build", "test", "publish":
		return true
	default:
		return false
	}
}

func dotnetBoolean(inputs ir.OrderedMap[ir.Expr], key, want string) bool {
	value, present := inputs.Get(key)
	if !present {
		return false
	}
	text, valid := setupLiteral(value)
	return valid && text == want
}

// shellSafePath allowlists the characters: the value is written unquoted into
// a bash run script.
func shellSafePath(value string) bool {
	const safe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_./-"
	return plainRelativePath(value) && !strings.HasPrefix(value, "-") && strings.Trim(value, safe) == ""
}

func dotnetProject(project string) bool { return shellSafePath(project) }

func safeDotnetArguments(arguments string) bool {
	if strings.ContainsAny(arguments, "\r\n'\"`;$|&<>()\\") {
		return false
	}
	fields := strings.Fields(arguments)
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "--no-restore", "--no-build":
		case "--configuration", "-c", "--output", "-o", "--framework", "--runtime", "--verbosity":
			i++
			if i >= len(fields) || !safeDotnetArgumentValue(fields[i]) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func safeDotnetArgumentValue(value string) bool {
	return shellSafePath(value)
}

// mapNuGetAction maps the restore command of NuGetCommand@2 to a nuget restore
// run step on GitHub-hosted Windows runners, whose images preinstall NuGet.exe.
// Only literal, shell-safe paths and the default or literal nuget.config feed
// selection are supported; other runners, pack, push, custom, internal and
// external feeds, service connections and dynamic values stay placeholders.
func (m stepsMapper) mapNuGetAction(job ir.Job, step ir.Step, id string) (Outcome, *StepFragment, bool) {
	action := step.Action
	if !strings.EqualFold(action.Provider, "azure-pipelines") || !strings.EqualFold(action.Name, "NuGetCommand") || action.Version != "2" {
		return Outcome{}, nil, false
	}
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
	placeholder := func() (Outcome, *StepFragment, bool) {
		if len(findings) == 0 {
			finding(manualConversionCode, nil)
		}
		return placeholderOutcome(id, findings), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step)}, true
	}
	present := func(keys ...string) bool {
		for _, key := range keys {
			if _, ok := action.With.Get(key); ok {
				return true
			}
		}
		return false
	}
	if !hostedWindowsRunner(job.Runner) {
		finding(manualConversionCode, nil)
		return placeholder()
	}
	if strings.Contains(step.Name, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	allowed := map[string]bool{
		"command": true, "solution": true, "restoreSolution": true,
		"selectOrConfig": true, "feedsToUse": true, "includeNuGetOrg": true,
		"nugetConfigPath": true, "noCache": true, "disableParallelProcessing": true,
		"packagesDirectory": true, "restoreDirectory": true, "verbosityRestore": true,
	}
	for input := range action.With.All() {
		if !allowed[input] {
			finding(manualConversionCode, map[string]any{"input": input})
		}
	}
	if command, ok := action.With.Get("command"); ok {
		text, valid := setupLiteral(command)
		if !valid || !strings.EqualFold(text, "restore") {
			finding(manualConversionCode, map[string]any{"input": "command"})
		}
	}
	feedMode := "select"
	if present("selectOrConfig", "feedsToUse") {
		text, ok := setupLiteralAliases(action.With, "selectOrConfig", "feedsToUse")
		switch {
		case !ok:
			finding(manualConversionCode, map[string]any{"input": "selectOrConfig"})
		case strings.EqualFold(text, "select"):
			feedMode = "select"
		case strings.EqualFold(text, "config"):
			feedMode = "config"
		default:
			finding(manualConversionCode, map[string]any{"input": "selectOrConfig"})
		}
	}
	solution, solutionOK := setupLiteralAliases(action.With, "solution", "restoreSolution")
	if !solutionOK || !shellSafePath(solution) {
		finding(manualConversionCode, map[string]any{"input": "solution"})
	}
	configPath := ""
	if feedMode == "config" {
		var configOK bool
		configPath, configOK = setupLiteralAliases(action.With, "nugetConfigPath")
		if !configOK || !shellSafePath(configPath) {
			finding(manualConversionCode, map[string]any{"input": "nugetConfigPath"})
		}
		if present("includeNuGetOrg") {
			finding(manualConversionCode, map[string]any{"input": "includeNuGetOrg"})
		}
	} else {
		if present("nugetConfigPath") {
			finding(manualConversionCode, map[string]any{"input": "nugetConfigPath"})
		}
		if value, ok := action.With.Get("includeNuGetOrg"); ok {
			text, valid := setupLiteral(value)
			if !valid || text != "true" {
				finding(manualConversionCode, map[string]any{"input": "includeNuGetOrg"})
			}
		}
	}
	boolean := func(key string) bool {
		value, ok := action.With.Get(key)
		if !ok {
			return false
		}
		text, valid := setupLiteral(value)
		if !valid || (text != "true" && text != "false") {
			finding(manualConversionCode, map[string]any{"input": key})
			return false
		}
		return text == "true"
	}
	noCache := boolean("noCache")
	disableParallel := boolean("disableParallelProcessing")
	packages := ""
	if present("packagesDirectory", "restoreDirectory") {
		text, ok := setupLiteralAliases(action.With, "packagesDirectory", "restoreDirectory")
		if !ok || !shellSafePath(text) {
			finding(manualConversionCode, map[string]any{"input": "packagesDirectory"})
		} else {
			packages = text
		}
	}
	verbosity := "detailed"
	if value, ok := action.With.Get("verbosityRestore"); ok {
		text, valid := setupLiteral(value)
		switch {
		case !valid:
			finding(manualConversionCode, map[string]any{"input": "verbosityRestore"})
		case strings.EqualFold(text, "detailed"):
			verbosity = "detailed"
		case strings.EqualFold(text, "normal"):
			verbosity = "normal"
		case strings.EqualFold(text, "quiet"):
			verbosity = "quiet"
		default:
			finding(manualConversionCode, map[string]any{"input": "verbosityRestore"})
		}
	}
	if len(findings) > 0 {
		return placeholder()
	}
	parts := []string{"nuget", "restore", solution}
	if noCache {
		parts = append(parts, "-NoCache")
	}
	if packages != "" {
		parts = append(parts, "-PackagesDirectory", packages)
	}
	if verbosity != "" {
		parts = append(parts, "-Verbosity", verbosity)
	}
	if feedMode == "config" {
		parts = append(parts, "-ConfigFile", configPath)
	} else {
		parts = append(parts, "-Source", "https://api.nuget.org/v3/index.json")
	}
	if disableParallel {
		parts = append(parts, "-DisableParallelProcessing")
	}
	fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Shell: "bash", Run: strings.Join(parts, " ")}}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	// shortcut: select-feed NuGet.config generation and NuGet.exe version differ, revisit when a pinned NuGet is emitted
	finding(approximationCode, map[string]any{"difference": "NuGetCommand feed selection and NuGet.exe version differ from nuget restore"})
	return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: diag.FidelityApproximated}, Diagnostics: findings}, fragment, true
}

const githubRunIDTag = "$GITHUB_RUN_ID"

func isDockerCommand(command string) bool {
	switch strings.ToLower(command) {
	case "login", "push", "build", "buildandpush":
		return true
	default:
		return false
	}
}

// mapDockerAction maps the safe Docker@2 command subset. A literal service
// connection is represented by GitHub vars/secrets; its host is never guessed.
func (m stepsMapper) mapDockerAction(job ir.Job, step ir.Step, stepIndex int, id string, namer *naming.Namer) (Outcome, *StepFragment, bool) {
	action := step.Action
	if !strings.EqualFold(action.Provider, "azure-pipelines") || !strings.EqualFold(action.Name, "Docker") || action.Version != "2" {
		return Outcome{}, nil, false
	}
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
	placeholder := func() (Outcome, *StepFragment, bool) {
		if len(findings) == 0 {
			finding(manualConversionCode, nil)
		}
		return placeholderOutcome(id, findings), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step)}, true
	}
	if strings.Contains(step.Name, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	command := ""
	if value, present := action.With.Get("command"); !present {
		finding(manualConversionCode, map[string]any{"input": "command"})
	} else if text, valid := setupLiteral(value); !valid || !isDockerCommand(text) {
		finding(manualConversionCode, map[string]any{"input": "command"})
	} else {
		command = strings.ToLower(text)
	}
	serviceConnection := ""
	if value, present := action.With.Get("containerRegistry"); present {
		text, valid := setupLiteral(value)
		if !valid || text == "" {
			finding(manualConversionCode, map[string]any{"input": "containerRegistry"})
		} else {
			serviceConnection = text
		}
	}
	if serviceConnection == "" && dockerPriorLogin(job, stepIndex) {
		finding(manualConversionCode, map[string]any{"difference": "an earlier step may leave a logged-in container registry"})
	}
	if command != "build" && serviceConnection == "" {
		finding(manualConversionCode, map[string]any{"difference": "Docker push/login requires a literal containerRegistry service connection"})
	}
	allowed := map[string]bool{
		"command": true, "containerRegistry": true, "repository": true,
		"Dockerfile": true, "buildContext": true, "tags": true, "arguments": true,
		"addPipelineData": true, "addBaseImageData": true,
	}
	for input := range action.With.All() {
		if !allowed[input] {
			finding(manualConversionCode, map[string]any{"input": input})
		}
	}
	for _, key := range []string{"addPipelineData", "addBaseImageData"} {
		if value, present := action.With.Get(key); present {
			text, valid := setupLiteral(value)
			if !valid || (text != "true" && text != "false") {
				finding(manualConversionCode, map[string]any{"input": key})
			}
		}
	}
	dockerfile := ""
	if command == "build" || command == "buildandpush" {
		if value, present := action.With.Get("Dockerfile"); !present {
			finding(manualConversionCode, map[string]any{"input": "Dockerfile"})
		} else if text, valid := setupLiteral(value); !valid || !shellSafePath(text) {
			finding(manualConversionCode, map[string]any{"input": "Dockerfile"})
		} else {
			dockerfile = text
		}
	}
	context := ""
	if dockerfile != "" {
		context = path.Dir(dockerfile)
	}
	if value, present := action.With.Get("buildContext"); present && (command == "build" || command == "buildandpush") {
		text, valid := setupLiteral(value)
		switch {
		case !valid:
			finding(manualConversionCode, map[string]any{"input": "buildContext"})
		case text == "**":
		case !shellSafePath(text):
			finding(manualConversionCode, map[string]any{"input": "buildContext"})
		default:
			context = text
		}
	}
	repository := ""
	if value, present := action.With.Get("repository"); present && command != "login" {
		text, valid := setupLiteral(value)
		if !valid || !dockerRepository(text) {
			finding(manualConversionCode, map[string]any{"input": "repository"})
		} else {
			repository = text
		}
	}
	var tags []string
	buildIDTag := false
	if value, present := action.With.Get("tags"); present && command != "login" {
		var ok bool
		tags, buildIDTag, ok = dockerTags(value)
		if !ok {
			finding(manualConversionCode, map[string]any{"input": "tags"})
		}
	} else if command != "login" {
		// task.json defaults tags to $(Build.BuildId).
		tags = []string{githubRunIDTag}
		buildIDTag = true
	}
	var arguments []string
	if value, present := action.With.Get("arguments"); present && (command == "build" || command == "buildandpush") {
		text, valid := setupLiteral(value)
		if !valid {
			finding(manualConversionCode, map[string]any{"input": "arguments"})
		} else {
			fields, ok := safeDockerArguments(text)
			if !ok {
				finding(manualConversionCode, map[string]any{"input": "arguments"})
			} else {
				arguments = fields
			}
		}
	}
	if len(findings) > 0 {
		return placeholder()
	}
	registryVar, usernameSecret, passwordSecret := "", "", ""
	if serviceConnection != "" {
		var err error
		registryVar, usernameSecret, passwordSecret, err = namer.ServiceConnectionNames(serviceConnection)
		if err != nil || registryVar == "" {
			finding(manualConversionCode, map[string]any{"input": "containerRegistry"})
			return placeholder()
		}
	}
	image := repository
	if registryVar != "" {
		image = "$DOCKER_REGISTRY/" + repository
	}
	buildParts := []string{"docker", "build", "-f", dockerfile}
	buildParts = append(buildParts, arguments...)
	if repository != "" {
		if len(tags) == 0 {
			buildParts = append(buildParts, "-t", image)
		} else {
			for _, tag := range tags {
				buildParts = append(buildParts, "-t", image+":"+tag)
			}
		}
	}
	buildParts = append(buildParts, context)
	run := ""
	switch command {
	case "build":
		run = strings.Join(buildParts, " ")
	case "push":
		for _, tag := range tags {
			if run != "" {
				run += "\n"
			}
			run += "docker push " + image + ":" + tag
		}
	case "buildandpush":
		run = strings.Join(buildParts, " ")
		for _, tag := range tags {
			run += "\ndocker push " + image + ":" + tag
		}
	case "login":
		run = ""
	}
	fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Shell: "bash", Run: run}}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	if serviceConnection != "" {
		operation := *fragment
		login := StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{
			Name: "Login to container registry", Shell: "bash",
			Run: `printf '%s' "$DOCKER_PASSWORD" | docker login "$DOCKER_REGISTRY" --username "$DOCKER_USERNAME" --password-stdin`,
		}, Env: []Entry{
			{Node: id, Key: "DOCKER_REGISTRY", Value: model.String("${{ vars." + registryVar + " }}")},
			{Node: id, Key: "DOCKER_USERNAME", Value: model.String("${{ secrets." + usernameSecret + " }}")},
			{Node: id, Key: "DOCKER_PASSWORD", Value: model.String("${{ secrets." + passwordSecret + " }}")},
		}, RequiredSecrets: []string{usernameSecret, passwordSecret}}
		login.Step.If = dockerCredentialGuard
		operation.Step.If = dockerCredentialGuard
		fragment.Step.If = dockerCredentialGuard
		if operation.Step.Run != "" {
			login.Step.Run += "\n" + operation.Step.Run
		}
		fragment = &login
		if command == "login" {
			fragment.Step.Run = strings.TrimSuffix(fragment.Step.Run, "\n")
		}
	}
	if serviceConnection != "" {
		finding(approximationCode, map[string]any{"difference": "set GitHub var " + registryVar + " and secrets " + usernameSecret + " and " + passwordSecret + " for Azure service connection " + serviceConnection + "; on pull requests the whole step is skipped, including any build"})
	}
	// shortcut: Azure image labels are not emitted, revisit when metadata labels are mapped
	finding(approximationCode, map[string]any{"difference": "Azure Docker@2 image labels (pipeline, source and base image metadata) are not emitted"})
	if repository != "" && buildIDTag {
		finding(approximationCode, map[string]any{"difference": "Azure Build.BuildId tags become the GitHub run id through GITHUB_RUN_ID"})
	}
	return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: diag.FidelityApproximated}, Diagnostics: findings}, fragment, true
}

//nolint:gosec // this is an event predicate, not a credential.
const dockerCredentialGuard = "github.event_name != 'pull_request' && github.event_name != 'pull_request_target'"

func dockerPriorLogin(job ir.Job, stepIndex int) bool {
	if job.Container != nil {
		return true
	}
	for index := range job.Services {
		if job.Services[index].Container.Credentials != nil {
			return true
		}
	}
	if stepIndex > len(job.Steps) {
		stepIndex = len(job.Steps)
	}
	for index := 0; index < stepIndex; index++ {
		prior := job.Steps[index]
		switch prior.Kind {
		case ir.StepRun:
			if prior.Run != nil && dockerScriptMayLogin(prior.Run.Script) {
				return true
			}
		case ir.StepAction:
			// Many tasks can log in (Docker, AzureCLI, third-party actions) and
			// that cannot be proven otherwise, so any earlier task blocks the mapping.
			return true
		}
	}
	return false
}

func dockerScriptMayLogin(script string) bool {
	lower := strings.ToLower(script)
	return strings.Contains(lower, "login") || strings.Contains(lower, "docker") || strings.Contains(lower, "podman")
}

func dockerRepository(value string) bool {
	if value == "" || len(value) > 255 || strings.ToLower(value) != value || !shellSafePath(value) {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || !lowerAlphaNum(part[0]) || !lowerAlphaNum(part[len(part)-1]) {
			return false
		}
	}
	return true
}

func lowerAlphaNum(char byte) bool {
	return char >= 'a' && char <= 'z' || char >= '0' && char <= '9'
}

func dockerTags(expr ir.Expr) ([]string, bool, bool) {
	raw := ""
	switch {
	case expr.Kind == ir.ExprMacro && expr.Macro != nil && !expr.Macro.Secret && expr.Macro.Name == "Build.BuildId":
		raw = "$(Build.BuildId)"
	case expr.Kind == ir.ExprLiteral && expr.Literal != nil && expr.Literal.Type == ir.LiteralString:
		raw = expr.Literal.String
	default:
		return nil, false, false
	}
	var tags []string
	buildID := false
	for _, tag := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == ',' }) {
		if tag == "$(Build.BuildId)" {
			tags = append(tags, githubRunIDTag)
			buildID = true
			continue
		}
		if !dockerTag(tag) {
			return nil, false, false
		}
		tags = append(tags, tag)
	}
	return tags, buildID, true
}

func dockerTag(tag string) bool {
	if tag == "" || len(tag) > 128 {
		return false
	}
	for index := 0; index < len(tag); index++ {
		char := tag[index]
		if index == 0 {
			if !lowerAlphaNum(char) && char != 'A' && char != 'Z' && char != '_' {
				return false
			}
			continue
		}
		if !lowerAlphaNum(char) && char != 'A' && char != 'Z' && char != '_' && char != '.' && char != '-' {
			return false
		}
	}
	return true
}

func safeDockerArguments(arguments string) ([]string, bool) {
	arguments = strings.ReplaceAll(arguments, "\n", " ")
	if strings.ContainsAny(arguments, "\r'\"`;$|&<>()\\{}*?[]!~#") {
		return nil, false
	}
	fields := strings.Fields(arguments)
	for index := 0; index < len(fields); index++ {
		switch fields[index] {
		case "--no-cache", "--pull":
		case "--build-arg", "--target", "--platform", "--network", "--label", "--progress", "--cache-from", "--cache-to":
			index++
			if index >= len(fields) || !dockerArgumentValue(fields[index]) {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return fields, true
}

func dockerArgumentValue(value string) bool {
	if value == "" || strings.HasPrefix(value, "-") {
		return false
	}
	const allowed = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_./:@=+,-%"
	return strings.Trim(value, allowed) == ""
}

func hostedWindowsRunner(req ir.RunnerReq) bool {
	if req.Pool != "" && !strings.EqualFold(req.Pool, "Azure Pipelines") {
		return false
	}
	if len(req.Labels) > 0 || len(req.Demands) > 0 || (req.Arch != "" && req.Arch != "x64") {
		return false
	}
	rule, ok := runnerTable[strings.ToLower(req.Image)]
	if !ok || rule.os != "windows" {
		return false
	}
	return req.OS == "" || strings.EqualFold(req.OS, rule.os)
}

// mapArtifactAction maps only the artifact shapes that GitHub can perform in
// the same workflow run. Azure locations, cross-run downloads and dynamic
// paths remain placeholders rather than changing where data is stored.
func (m stepsMapper) mapArtifactAction(job ir.Job, step ir.Step, id string) (Outcome, *StepFragment, bool) {
	action := step.Action
	if !strings.EqualFold(action.Provider, "azure-pipelines") {
		return Outcome{}, nil, false
	}
	upload, download := false, false
	switch {
	case strings.EqualFold(action.Name, "PublishPipelineArtifact") && action.Version == "1":
		upload = true
	case strings.EqualFold(action.Name, "PublishBuildArtifacts") && action.Version == "1":
		upload = true
	case strings.EqualFold(action.Name, "DownloadPipelineArtifact") && (action.Version == "1" || action.Version == "2"):
		download = true
	default:
		return Outcome{}, nil, false
	}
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
	placeholder := func() (Outcome, *StepFragment, bool) {
		if len(findings) == 0 {
			finding(manualConversionCode, nil)
		}
		return placeholderOutcome(id, findings), &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Kind: StepPlaceholder, Code: findings[0].Code, Name: PlaceholderStepName(step)}, true
	}
	value := func(keys ...string) (ir.Expr, bool) {
		for _, key := range keys {
			if v, ok := action.With.Get(key); ok {
				return v, true
			}
		}
		return ir.Expr{}, false
	}
	literal := func(keys ...string) (string, bool) {
		return setupLiteralAliases(action.With, keys...)
	}
	if strings.Contains(step.Name, "${{") {
		finding(expressionDelimiterCode, map[string]any{"field": "name"})
	}
	allowed := map[string]bool{}
	if upload {
		if strings.EqualFold(action.Name, "PublishPipelineArtifact") {
			allowed["path"], allowed["targetPath"] = true, true
			allowed["artifact"], allowed["artifactName"] = true, true
			allowed["publishLocation"], allowed["artifactType"] = true, true
			if _, present := value("publishLocation", "artifactType", "ArtifactType"); present {
				location, ok := literal("publishLocation", "artifactType", "ArtifactType")
				if !ok || !strings.EqualFold(strings.TrimSpace(location), "pipeline") {
					finding(manualConversionCode, map[string]any{"input": "publishLocation"})
				}
			}
		} else {
			allowed["PathtoPublish"], allowed["ArtifactName"] = true, true
			allowed["publishLocation"], allowed["ArtifactType"] = true, true
			if _, present := value("publishLocation", "ArtifactType"); present {
				location, ok := literal("publishLocation", "ArtifactType")
				if !ok || !strings.EqualFold(strings.TrimSpace(location), "Container") {
					finding(manualConversionCode, map[string]any{"input": "publishLocation"})
				}
			}
		}
	} else {
		for _, key := range []string{"source", "buildType", "artifact", "artifactName", "path", "targetPath", "downloadPath", "patterns", "itemPattern"} {
			allowed[key] = true
		}
		if _, present := value("source", "buildType"); present {
			source, ok := literal("source", "buildType")
			if !ok || !strings.EqualFold(strings.TrimSpace(source), "current") {
				finding(manualConversionCode, map[string]any{"input": "source"})
			}
		}
	}
	for input := range action.With.All() {
		if !allowed[input] {
			finding(manualConversionCode, map[string]any{"input": input})
		}
	}
	nameAliases := []string{"artifact", "artifactName"}
	if upload && strings.EqualFold(action.Name, "PublishBuildArtifacts") {
		nameAliases = []string{"ArtifactName"}
	}
	artifactName, nameOK := literal(nameAliases...)
	if !nameOK && strings.EqualFold(action.Name, "PublishBuildArtifacts") {
		artifactName, nameOK = "drop", true
	}
	pathAliases := []string{"path", "targetPath", "downloadPath"}
	if upload && strings.EqualFold(action.Name, "PublishBuildArtifacts") {
		pathAliases = []string{"PathtoPublish"}
	}
	path, pathOK := literal(pathAliases...)
	if !nameOK || !validArtifactName(artifactName) || !pathOK || !plainRelativePath(path) {
		finding(manualConversionCode, nil)
	}
	if download {
		if filter, present := value("patterns", "itemPattern"); present {
			pattern, ok := setupLiteral(filter)
			if !ok || pattern != "**" {
				finding(manualConversionCode, map[string]any{"input": "patterns"})
			}
		}
	}
	if len(findings) > 0 {
		return placeholder()
	}
	targetAction := uploadArtifactAction
	if download {
		targetAction = downloadArtifactAction
	}
	entry, ok := lockedAction(m.lock, targetAction)
	if !ok {
		finding(actionMissingCode, map[string]any{"action": targetAction})
		return placeholder()
	}
	if !catalog.RuntimeAllowed(entry.RunsUsing) {
		finding(actionRuntimeCode, map[string]any{"action": entry.Name, "runtime": entry.RunsUsing})
		return placeholder()
	}
	with := []Entry{{Node: id, Key: "name", Value: model.String(artifactName)}, {Node: id, Key: "path", Value: model.String(path)}}
	fidelity := step.Fidelity
	if !validFidelity(fidelity) {
		fidelity = diag.FidelityExact
	}
	if upload {
		finding(approximationCode, map[string]any{"difference": "GitHub upload-artifact file-matching and retention behavior differs from Azure artifacts"})
		fidelity = diag.FidelityApproximated
		with = append(with, Entry{Node: id, Key: "if-no-files-found", Value: model.String("error")})
	}
	fragment := &StepFragment{Node: id, JobID: job.ID, StepID: step.ID, Step: model.Step{Uses: entry.Name + "@" + entry.SHA}, UsesComment: entry.Version, With: with}
	if step.Name != step.ID {
		fragment.Step.Name = step.Name
	}
	return Outcome{Disposition: Disposition{ID: id, Kind: "emitted", Fidelity: fidelity}, Diagnostics: findings}, fragment, true
}

func validArtifactName(name string) bool {
	return name != "" && !strings.ContainsAny(name, ":<>|*?\r\n\\/")
}

func plainRelativePath(path string) bool {
	if path == "" || strings.Contains(path, "$") || strings.HasPrefix(path, "~") || strings.HasPrefix(path, "/") || strings.HasPrefix(path, "\\") || strings.Contains(path, "\\") || filepath.IsAbs(path) {
		return false
	}
	if len(path) >= 2 && path[1] == ':' {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func setupLiteral(expr ir.Expr) (string, bool) {
	if expr.Kind != ir.ExprLiteral || expr.Literal == nil || expr.Literal.Type != ir.LiteralString {
		return "", false
	}
	text := expr.Literal.String
	return text, !strings.Contains(text, "${{") && !strings.Contains(text, "$(") && !strings.Contains(text, "$[")
}

func setupLiteralAliases(inputs ir.OrderedMap[ir.Expr], keys ...string) (string, bool) {
	var text string
	present := false
	for _, key := range keys {
		value, ok := inputs.Get(key)
		if !ok {
			continue
		}
		literal, valid := setupLiteral(value)
		if !valid || present && literal != text {
			return "", false
		}
		text, present = literal, true
	}
	return text, present
}

func setupVersion(expr ir.Expr) bool {
	text, ok := setupLiteral(expr)
	if !ok || text == "" {
		return false
	}
	text = strings.TrimPrefix(text, ">=")
	parts := strings.Split(text, ".")
	if len(parts) > 3 {
		return false
	}
	for i, part := range parts {
		if part == "x" && i == len(parts)-1 {
			continue
		}
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return false
		}
	}
	return true
}

func lockedAction(lock catalog.ActionsLock, name string) (catalog.LockedAction, bool) {
	for _, action := range lock.Actions {
		if strings.EqualFold(action.Name, name) {
			return action, true
		}
	}
	return catalog.LockedAction{}, false
}

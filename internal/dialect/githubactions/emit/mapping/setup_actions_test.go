package mapping

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/google/go-cmp/cmp"
)

func TestSetupActions(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: setupNodeAction, Version: "v7", SHA: strings.Repeat("a", 40), RunsUsing: "node24"},
		{Name: setupPythonAction, Version: "v7", SHA: strings.Repeat("b", 40), RunsUsing: "node24"},
	}}
	cases := []struct{ name, task, input, key string }{
		{"node", "NodeTool", "20.x", "node-version"},
		{"python", "UsePythonVersion", "3.12", "python-version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("versionSpec", ir.StringLiteral(tc.input))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "setup", Name: "setup", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: tc.task, Version: "0", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "emitted" || step.With[0].Key != tc.key || step.With[0].Value.Value != tc.input {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
		})
	}
}

func TestSetupActionFallbackDoesNotLeakSecretLikeInputs(t *testing.T) {
	for _, secret := range []string{"$(MY_SECRET)", "${{ secrets.X }}"} {
		t.Run(secret, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("versionSpec", ir.StringLiteral(secret))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "setup", Name: "setup", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "NodeTool", Version: "0", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			if out.Outcomes[0].Disposition.Kind != "placeholder" {
				t.Fatalf("outcome=%+v", out.Outcomes[0])
			}
			for _, finding := range out.Outcomes[0].Diagnostics {
				if strings.Contains(finding.Message, secret) {
					t.Fatalf("diagnostic leaked %q: %+v", secret, finding)
				}
			}
			step := out.Fragments[0].Steps[0]
			if strings.Contains(step.Step.Uses, secret) || len(step.With) != 0 {
				t.Fatalf("output leaked %q: %+v", secret, step)
			}
		})
	}
}

func TestCacheAction(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{{Name: cacheAction, Version: "v6.1.0", SHA: strings.Repeat("c", 40), RunsUsing: "node24"}}}
	cases := []struct {
		name, key, restore, path, wantKey, wantRestore string
	}{
		{"literal-os-hash", `npm | "package-lock.json" | $(Agent.OS) | src/*.lock, src/*.json`, "npm | $(Agent.OS) |", "node_modules", "npm-package-lock.json-${{ runner.os }}-${{ hashFiles('src/*.lock', 'src/*.json') }}", "npm-${{ runner.os }}-"},
		{"quoted os and exclusion", `nuget | "$(Agent.OS)" | **/packages.lock.json,!**/bin/**`, `nuget | "$(Agent.OS)"`, "dist", "nuget-${{ runner.os }}-${{ hashFiles('**/packages.lock.json', '!**/bin/**') }}", "nuget-${{ runner.os }}"},
		{"literal", "cache-v1", "cache-", "dist/cache", "cache-v1", "cache-"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("key", ir.StringLiteral(tc.key))
			inputs.Set("path", ir.StringLiteral(tc.path))
			inputs.Set("restoreKeys", ir.StringLiteral(tc.restore))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "cache", Name: "cache", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Cache", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "emitted" || out.Outcomes[0].Disposition.Fidelity != diag.FidelityApproximated || step.Step.Uses != "actions/cache@"+strings.Repeat("c", 40) || step.With[0].Value.Value != tc.wantKey || step.With[2].Value.Value != tc.wantRestore {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
		})
	}
}

func TestCacheActionRejectsInjection(t *testing.T) {
	for _, value := range []string{"${{ secrets.X }}", `"bad"quote`, "safe\nnewline"} {
		t.Run(value, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("key", ir.StringLiteral(value))
			inputs.Set("path", ir.StringLiteral("dist"))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "cache", Name: "cache", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Cache", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			if out.Outcomes[0].Disposition.Kind != "placeholder" || len(out.Fragments[0].Steps[0].With) != 0 {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], out.Fragments[0].Steps[0])
			}
		})
	}
}

func TestDotnetActions(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{{Name: setupDotnetAction, Version: "v6", SHA: strings.Repeat("d", 40), RunsUsing: "node24"}}}
	cases := []struct {
		name, task, want string
		inputs           [][2]string
	}{
		{"setup sdk", "UseDotNet", "emitted", [][2]string{{"packageType", "sdk"}, {"version", "8.0.x"}}},
		{"runtime", "UseDotNet", "placeholder", [][2]string{{"packageType", "runtime"}, {"version", "8.0.x"}}},
		{"build", "DotNetCoreCLI", "emitted", [][2]string{{"command", "build"}, {"projects", "src/app/app.csproj"}, {"arguments", "--configuration Release --no-restore"}}},
		{"test default results", "DotNetCoreCLI", "placeholder", [][2]string{{"command", "test"}, {"projects", "src/app/app.csproj"}}},
		{"test no results", "DotNetCoreCLI", "emitted", [][2]string{{"command", "test"}, {"projects", "src/app/app.csproj"}, {"publishTestResults", "false"}}},
		{"glob project", "DotNetCoreCLI", "placeholder", [][2]string{{"command", "build"}, {"projects", "**/*.csproj"}}},
		{"feed alias", "DotNetCoreCLI", "placeholder", [][2]string{{"command", "restore"}, {"projects", "src/app/app.csproj"}, {"feedsToUse", "select"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			for _, input := range tc.inputs {
				inputs.Set(input[0], ir.StringLiteral(input[1]))
			}
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "dotnet", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: tc.task, Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Outcomes[0].Disposition.Kind; got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
			if tc.name == "build" && out.Fragments[0].Steps[0].Step.Run != "dotnet build src/app/app.csproj --configuration Release --no-restore" {
				t.Fatalf("step=%+v", out.Fragments[0].Steps[0])
			}
		})
	}
}

func TestArtifactActions(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: uploadArtifactAction, Version: "v7.0.2", SHA: strings.Repeat("a", 40), RunsUsing: "node24"},
		{Name: downloadArtifactAction, Version: "v8.0.2", SHA: strings.Repeat("b", 40), RunsUsing: "node24"},
	}}
	cases := []struct{ name, version, pathKey, nameKey, action, want string }{
		{"pipeline", "1", "targetPath", "artifact", "PublishPipelineArtifact", uploadArtifactAction},
		{"build", "1", "PathtoPublish", "ArtifactName", "PublishBuildArtifacts", uploadArtifactAction},
		{"download", "2", "path", "artifact", "DownloadPipelineArtifact", downloadArtifactAction},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set(tc.pathKey, ir.StringLiteral("dist"))
			inputs.Set(tc.nameKey, ir.StringLiteral("release"))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "artifact", Name: "artifact", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: tc.action, Version: tc.version, With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "emitted" || !strings.HasPrefix(step.Step.Uses, tc.want+"@") || step.With[0].Value.Value != "release" || step.With[1].Value.Value != "dist" {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
		})
	}
}

func TestArtifactActionAliasesAndConflicts(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: uploadArtifactAction, Version: "v7.0.2", SHA: strings.Repeat("a", 40), RunsUsing: "node24"},
		{Name: downloadArtifactAction, Version: "v8.0.2", SHA: strings.Repeat("b", 40), RunsUsing: "node24"},
	}}
	cases := []struct {
		name, task, version string
		inputs              [][2]string
		want                string
	}{
		{"download v1 name", "DownloadPipelineArtifact", "1", [][2]string{{"artifactName", "release"}, {"targetPath", "dist"}}, "emitted"},
		{"download v2 name", "DownloadPipelineArtifact", "2", [][2]string{{"artifactName", "release"}, {"path", "dist"}}, "emitted"},
		{"pipeline upload aliases", "PublishPipelineArtifact", "1", [][2]string{{"artifact", "release"}, {"path", "dist"}, {"artifactType", "pipeline"}, {"publishLocation", "pipeline"}}, "emitted"},
		{"build upload control aliases", "PublishBuildArtifacts", "1", [][2]string{{"ArtifactName", "release"}, {"PathtoPublish", "dist"}, {"ArtifactType", "Container"}, {"publishLocation", "Container"}}, "emitted"},
		{"conflicting names", "DownloadPipelineArtifact", "2", [][2]string{{"artifact", "release"}, {"artifactName", "other"}, {"path", "dist"}}, "placeholder"},
		{"conflicting paths", "DownloadPipelineArtifact", "2", [][2]string{{"artifact", "release"}, {"path", "dist"}, {"targetPath", "other"}}, "placeholder"},
		{"dynamic control alias", "DownloadPipelineArtifact", "2", [][2]string{{"artifact", "release"}, {"path", "dist"}, {"source", "current"}, {"buildType", "$(source)"}}, "placeholder"},
		{"conflicting upload control aliases", "PublishPipelineArtifact", "1", [][2]string{{"artifact", "release"}, {"path", "dist"}, {"artifactType", "pipeline"}, {"publishLocation", "filepath"}}, "placeholder"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			for _, input := range tc.inputs {
				inputs.Set(input[0], ir.StringLiteral(input[1]))
			}
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "artifact", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: tc.task, Version: tc.version, With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Outcomes[0].Disposition.Kind; got != tc.want {
				t.Fatalf("outcome=%+v", out.Outcomes[0])
			}
		})
	}
}

func TestArtifactActionFallbacks(t *testing.T) {
	for _, input := range []struct{ key, value string }{{"targetPath", "$(Build.ArtifactStagingDirectory)"}, {"artifact", "bad/name"}, {"source", "specific"}, {"source", "$(source)"}, {"patterns", "**/*.zip"}, {"targetPath", "../outside"}, {"targetPath", "dist/../../outside"}, {"targetPath", "C:/outside"}, {"targetPath", "//server/share"}, {"targetPath", "~/x"}} {
		t.Run(input.key, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("artifact", ir.StringLiteral("release"))
			inputs.Set("targetPath", ir.StringLiteral("dist"))
			inputs.Set(input.key, ir.StringLiteral(input.value))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "artifact", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "DownloadPipelineArtifact", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			if out.Outcomes[0].Disposition.Kind != "placeholder" || len(out.Fragments[0].Steps[0].With) != 0 {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], out.Fragments[0].Steps[0])
			}
		})
	}
}

func TestDuplicateArtifactUploadsArePlaceholders(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{{Name: uploadArtifactAction, Version: "v4", SHA: strings.Repeat("a", 40), RunsUsing: "node24"}}}
	for _, tc := range []struct {
		name         string
		action       string
		firstInputs  [][2]string
		secondInputs [][2]string
		want         string
	}{
		{"artifactName spelling", "PublishPipelineArtifact", [][2]string{{"artifactName", "same"}}, [][2]string{{"artifactName", "same"}}, "placeholder"},
		{"mixed spellings", "PublishPipelineArtifact", [][2]string{{"artifact", "same"}}, [][2]string{{"artifactName", "same"}}, "placeholder"},
		{"conflicting aliases", "PublishPipelineArtifact", [][2]string{{"artifact", "release"}, {"artifactName", "other"}}, [][2]string{{"artifact", "release"}}, "emitted"},
		{"PublishBuildArtifacts ArtifactName", "PublishBuildArtifacts", [][2]string{{"ArtifactName", "same"}}, [][2]string{{"ArtifactName", "same"}}, "placeholder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").withJob("test").build()
			for i, jobInputs := range [2][][2]string{tc.firstInputs, tc.secondInputs} {
				var inputs ir.OrderedMapBuilder[ir.Expr]
				for _, input := range jobInputs {
					inputs.Set(input[0], ir.StringLiteral(input[1]))
				}
				pathKey := "targetPath"
				if tc.action == "PublishBuildArtifacts" {
					pathKey = "PathtoPublish"
				}
				inputs.Set(pathKey, ir.StringLiteral("dist"))
				pipeline.Jobs[i].Steps = []ir.Step{{ID: "upload", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: tc.action, Version: "1", With: inputs.Build()}}}
			}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Outcomes[1].Disposition.Kind; got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestNuGetActions(t *testing.T) {
	cases := []struct {
		name   string
		inputs [][2]string
		want   string
	}{
		{"default command", [][2]string{{"solution", "src/App.sln"}}, "nuget restore src/App.sln -Verbosity detailed -Source https://api.nuget.org/v3/index.json"},
		{"flags and aliases", [][2]string{{"command", "restore"}, {"restoreSolution", "src/App.sln"}, {"restoreDirectory", "packages"}, {"noCache", "true"}, {"disableParallelProcessing", "true"}, {"verbosityRestore", "Quiet"}}, "nuget restore src/App.sln -NoCache -PackagesDirectory packages -Verbosity quiet -Source https://api.nuget.org/v3/index.json -DisableParallelProcessing"},
		{"config feed alias", [][2]string{{"command", "restore"}, {"restoreSolution", "src/App.sln"}, {"feedsToUse", "config"}, {"nugetConfigPath", "nuget.config"}}, "nuget restore src/App.sln -Verbosity detailed -ConfigFile nuget.config"},
		{"select nuget org", [][2]string{{"command", "restore"}, {"solution", "src/App.sln"}, {"feedsToUse", "select"}, {"includeNuGetOrg", "true"}}, "nuget restore src/App.sln -Verbosity detailed -Source https://api.nuget.org/v3/index.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			pipeline.Jobs[0].Runner = ir.RunnerReq{Image: "windows-2022", OS: "windows"}
			var inputs ir.OrderedMapBuilder[ir.Expr]
			for _, input := range tc.inputs {
				inputs.Set(input[0], ir.StringLiteral(input[1]))
			}
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "nuget", Name: "nuget", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "NuGetCommand", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "emitted" || out.Outcomes[0].Disposition.Fidelity != diag.FidelityApproximated || step.Step.Shell != "bash" || step.Step.Run != tc.want {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
		})
	}
}

func TestNuGetActionRejectsUnsafeOrUnsupported(t *testing.T) {
	cases := []struct {
		name   string
		inputs [][2]string
	}{
		{"pack", [][2]string{{"command", "pack"}, {"solution", "src/App.sln"}}},
		{"custom", [][2]string{{"command", "custom"}, {"solution", "src/App.sln"}}},
		{"dynamic command", [][2]string{{"command", "$(CMD)"}, {"solution", "src/App.sln"}}},
		{"missing solution", nil},
		{"glob solution", [][2]string{{"solution", "**/*.sln"}}},
		{"injected solution", [][2]string{{"solution", "src/a.sln;id"}}},
		{"macro solution", [][2]string{{"solution", "$(Build.SourcesDirectory)/App.sln"}}},
		{"conflicting solutions", [][2]string{{"solution", "src/a.sln"}, {"restoreSolution", "src/b.sln"}}},
		{"internal feed", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "select"}, {"vstsFeed", "Contoso/Feed"}}},
		{"external feed", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "select"}, {"externalFeedCredentials", "conn"}}},
		{"config missing path", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "config"}}},
		{"config external endpoints", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "config"}, {"nugetConfigPath", "nuget.config"}, {"externalEndpoints", "conn"}}},
		{"config include nuget org", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "config"}, {"nugetConfigPath", "nuget.config"}, {"includeNuGetOrg", "true"}}},
		{"config absolute path", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "config"}, {"nugetConfigPath", "/etc/nuget.config"}}},
		{"select with config path", [][2]string{{"solution", "src/App.sln"}, {"feedsToUse", "select"}, {"nugetConfigPath", "nuget.config"}}},
		{"include nuget org off", [][2]string{{"solution", "src/App.sln"}, {"includeNuGetOrg", "false"}}},
		{"dynamic include nuget org", [][2]string{{"solution", "src/App.sln"}, {"includeNuGetOrg", "$(FLAG)"}}},
		{"invalid no cache", [][2]string{{"solution", "src/App.sln"}, {"noCache", "yes"}}},
		{"dynamic parallel", [][2]string{{"solution", "src/App.sln"}, {"disableParallelProcessing", "$(P)"}}},
		{"unknown verbosity", [][2]string{{"solution", "src/App.sln"}, {"verbosityRestore", "Diagnostic"}}},
		{"absolute packages dir", [][2]string{{"solution", "src/App.sln"}, {"packagesDirectory", "/tmp/packages"}}},
		{"injected packages dir", [][2]string{{"solution", "src/App.sln"}, {"restoreDirectory", "packages;id"}}},
		{"unsupported pack input", [][2]string{{"solution", "src/App.sln"}, {"packagesToPack", "**/*.nuspec"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			pipeline.Jobs[0].Runner = ir.RunnerReq{Image: "windows-2022", OS: "windows"}
			var inputs ir.OrderedMapBuilder[ir.Expr]
			for _, input := range tc.inputs {
				inputs.Set(input[0], ir.StringLiteral(input[1]))
			}
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "nuget", Name: "nuget", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "NuGetCommand", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "placeholder" || step.Step.Run != "" || len(step.With) != 0 {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
			for _, d := range out.Outcomes[0].Diagnostics {
				if strings.Contains(d.Message, "$(") {
					t.Fatalf("diagnostic leaked macro: %+v", d)
				}
			}
		})
	}
}

func TestNuGetActionRequiresHostedWindowsRunner(t *testing.T) {
	cases := []struct {
		name   string
		runner ir.RunnerReq
		emit   bool
	}{
		{"windows 2022", ir.RunnerReq{Image: "windows-2022", OS: "windows"}, true},
		{"windows latest", ir.RunnerReq{Image: "windows-latest"}, true},
		{"linux", ir.RunnerReq{Image: "ubuntu-22.04", OS: "linux"}, false},
		{"unknown", ir.RunnerReq{}, false},
		{"self hosted", ir.RunnerReq{Image: "windows-2022", Pool: "Default"}, false},
		{"labels", ir.RunnerReq{Image: "windows-2022", Labels: []string{"self-hosted"}}, false},
		{"os mismatch", ir.RunnerReq{Image: "windows-2022", OS: "linux"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			pipeline.Jobs[0].Runner = tc.runner
			var inputs ir.OrderedMapBuilder[ir.Expr]
			inputs.Set("solution", ir.StringLiteral("src/App.sln"))
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "nuget", Name: "nuget", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "NuGetCommand", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if tc.emit {
				if out.Outcomes[0].Disposition.Kind != "emitted" || step.Step.Run != "nuget restore src/App.sln -Verbosity detailed -Source https://api.nuget.org/v3/index.json" {
					t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
				}
				return
			}
			if out.Outcomes[0].Disposition.Kind != "placeholder" || step.Step.Run != "" {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
		})
	}
}

func TestDockerBuildAction(t *testing.T) {
	cases := []struct {
		name   string
		inputs [][2]string
		want   string
		diags  int
	}{
		{"explicit", [][2]string{{"command", "build"}, {"repository", "contoso/web"}, {"Dockerfile", "src/Dockerfile"}, {"buildContext", "src"}, {"tags", "1.0\nlatest"}, {"arguments", "--build-arg CONFIG=Release --no-cache"}}, "docker build -f src/Dockerfile --build-arg CONFIG=Release --no-cache -t contoso/web:1.0 -t contoso/web:latest src", 1},
		{"default context and tag", [][2]string{{"command", "build"}, {"repository", "contoso/web"}, {"Dockerfile", "Dockerfile"}}, "docker build -f Dockerfile -t contoso/web:$GITHUB_RUN_ID .", 2},
		{"default build context input", [][2]string{{"command", "build"}, {"repository", "contoso/web"}, {"Dockerfile", "src/Dockerfile"}, {"buildContext", "**"}, {"tags", "latest"}}, "docker build -f src/Dockerfile -t contoso/web:latest src", 1},
		{"empty tags", [][2]string{{"command", "build"}, {"repository", "contoso/web"}, {"Dockerfile", "Dockerfile"}, {"tags", ""}}, "docker build -f Dockerfile -t contoso/web .", 1},
		{"no repository", [][2]string{{"command", "build"}, {"Dockerfile", "Dockerfile"}}, "docker build -f Dockerfile .", 1},
		{"build id tag", [][2]string{{"command", "build"}, {"repository", "contoso/web"}, {"Dockerfile", "Dockerfile"}, {"tags", "$(Build.BuildId)\nlatest"}}, "docker build -f Dockerfile -t contoso/web:$GITHUB_RUN_ID -t contoso/web:latest .", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			var inputs ir.OrderedMapBuilder[ir.Expr]
			for _, input := range tc.inputs {
				inputs.Set(input[0], ir.StringLiteral(input[1]))
			}
			pipeline.Jobs[0].Steps = []ir.Step{{ID: "docker", Name: "docker", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2", With: inputs.Build()}}}
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			step := out.Fragments[0].Steps[0]
			if out.Outcomes[0].Disposition.Kind != "emitted" || out.Outcomes[0].Disposition.Fidelity != diag.FidelityApproximated || step.Step.Shell != "bash" || step.Step.Run != tc.want {
				t.Fatalf("outcome=%+v step=%+v", out.Outcomes[0], step)
			}
			if len(out.Outcomes[0].Diagnostics) != tc.diags {
				t.Fatalf("diagnostics = %+v", out.Outcomes[0].Diagnostics)
			}
			for _, finding := range out.Outcomes[0].Diagnostics {
				if finding.Code != approximationCode {
					t.Fatalf("unexpected diagnostic: %+v", finding)
				}
			}
		})
	}
}

func TestDockerBuildRejectsUnsafeOrUnsupported(t *testing.T) {
	valid := [][2]string{{"command", "build"}, {"repository", "contoso/web"}, {"Dockerfile", "Dockerfile"}}
	with := func(extra ...[2]string) [][2]string {
		return append(append([][2]string{}, valid...), extra...)
	}
	dockerStep := func(inputs [][2]string) ir.Step {
		var builder ir.OrderedMapBuilder[ir.Expr]
		for _, input := range inputs {
			builder.Set(input[0], ir.StringLiteral(input[1]))
		}
		return ir.Step{ID: "docker", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2", With: builder.Build()}}
	}
	priorDocker := ir.Step{ID: "prior", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2"}}
	priorScript := ir.Step{ID: "prior", Kind: ir.StepRun, Run: &ir.RunStep{Script: "docker login example.com", Shell: "bash"}}
	cases := []struct {
		name      string
		inputs    [][2]string
		prior     []ir.Step
		container *ir.Container
	}{
		{"push", [][2]string{{"command", "push"}}, nil, nil},
		{"login", [][2]string{{"command", "login"}}, nil, nil},
		{"buildAndPush", [][2]string{{"command", "buildAndPush"}}, nil, nil},
		{"missing command", valid[1:], nil, nil},
		{"earlier docker step", with(), []ir.Step{priorDocker}, nil},
		{"earlier login script", with(), []ir.Step{priorScript}, nil},
		{"job container", with(), nil, &ir.Container{Image: "node:20"}},
		{"missing dockerfile", valid[:2], nil, nil},
		{"default dockerfile glob", with([2]string{"Dockerfile", "**/Dockerfile"}), nil, nil},
		{"injected dockerfile", with([2]string{"Dockerfile", "src/Dockerfile;id"}), nil, nil},
		{"absolute build context", with([2]string{"buildContext", "/src"}), nil, nil},
		{"injected build context", with([2]string{"buildContext", "src;id"}), nil, nil},
		{"uppercase repository", with([2]string{"repository", "Contoso/Web"}), nil, nil},
		{"injected repository", with([2]string{"repository", "contoso/web;id"}), nil, nil},
		{"injected tag", with([2]string{"tags", "latest;id"}), nil, nil},
		{"other macro tag", with([2]string{"tags", "$(TAG)"}), nil, nil},
		{"injected arguments", with([2]string{"arguments", "--build-arg X=$(Y)"}), nil, nil},
		{"unknown argument", with([2]string{"arguments", "--file other"}), nil, nil},
		{"dangling argument", with([2]string{"arguments", "--build-arg"}), nil, nil},
		{"unknown input", with([2]string{"container", "x"}), nil, nil},
		{"invalid pipeline data flag", with([2]string{"addPipelineData", "yes"}), nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			pipeline.Jobs[0].Container = tc.container
			pipeline.Jobs[0].Steps = append(append([]ir.Step{}, tc.prior...), dockerStep(tc.inputs))
			out, err := Run(pipeline, stepsMapper{})
			if err != nil {
				t.Fatal(err)
			}
			id := QualifyID("step", "build", "docker")
			var outcome Outcome
			for _, candidate := range out.Outcomes {
				if candidate.Disposition.ID == id {
					outcome = candidate
				}
			}
			step := out.Fragments[0].Steps[len(out.Fragments[0].Steps)-1]
			if outcome.Disposition.Kind != "placeholder" || step.Step.Run != "" || len(step.With) != 0 {
				t.Fatalf("outcome=%+v step=%+v", outcome, step)
			}
		})
	}
}

func TestDockerBuildAllowsUnrelatedEarlierScript(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build").build()
	var inputs ir.OrderedMapBuilder[ir.Expr]
	inputs.Set("command", ir.StringLiteral("build"))
	inputs.Set("repository", ir.StringLiteral("contoso/web"))
	inputs.Set("Dockerfile", ir.StringLiteral("Dockerfile"))
	inputs.Set("tags", ir.StringLiteral("latest"))
	pipeline.Jobs[0].Steps = []ir.Step{
		{ID: "test", Kind: ir.StepRun, Run: &ir.RunStep{Script: "npm test", Shell: "bash"}},
		{ID: "docker", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2", With: inputs.Build()}},
	}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatal(err)
	}
	id := QualifyID("step", "build", "docker")
	for _, outcome := range out.Outcomes {
		if outcome.Disposition.ID == id {
			if outcome.Disposition.Kind != "emitted" {
				t.Fatalf("outcome=%+v", outcome)
			}
			return
		}
	}
	t.Fatalf("missing outcome %s", id)
}

func TestDockerServiceConnectionEmitsSafeLoginAndQualifiedImage(t *testing.T) {
	var inputs ir.OrderedMapBuilder[ir.Expr]
	for _, input := range [][2]string{{"command", "build"}, {"containerRegistry", "acr-service-connection"}, {"repository", "contoso/web"}, {"Dockerfile", "Dockerfile"}, {"tags", "latest"}} {
		inputs.Set(input[0], ir.StringLiteral(input[1]))
	}
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Jobs[0].Steps = []ir.Step{{ID: "docker", Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2", With: inputs.Build()}}}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Fragments[0].Steps) != 2 || out.Fragments[0].Steps[0].Step.Run != `printf '%s' "$DOCKER_PASSWORD" | docker login "$DOCKER_REGISTRY" --username "$DOCKER_USERNAME" --password-stdin` {
		t.Fatalf("steps = %+v", out.Fragments[0].Steps)
	}
	if got := out.Fragments[0].Steps[1].Step.Run; got != "docker build -f Dockerfile -t $DOCKER_REGISTRY/contoso/web:latest ." {
		t.Fatalf("build = %q", got)
	}
	if diff := cmp.Diff([]string{"ACR_SERVICE_CONNECTION_USERNAME", "ACR_SERVICE_CONNECTION_PASSWORD"}, out.Fragments[0].RequiredSecrets); diff != "" {
		t.Fatalf("required secrets mismatch (-want +got):\n%s", diff)
	}
}

func TestDockerCredentialedCommandsGuardPullRequests(t *testing.T) {
	commands := []string{"login", "push", "buildAndPush"}
	pipeline := newPipeline("ci").withJob("build").build()
	for index, command := range commands {
		var inputs ir.OrderedMapBuilder[ir.Expr]
		inputs.Set("command", ir.StringLiteral(command))
		inputs.Set("containerRegistry", ir.StringLiteral("acr-"+command))
		if command != "login" {
			inputs.Set("repository", ir.StringLiteral("contoso/web"))
			inputs.Set("Dockerfile", ir.StringLiteral("Dockerfile"))
		}
		pipeline.Jobs[0].Steps = append(pipeline.Jobs[0].Steps, ir.Step{ID: "docker-" + string(rune('0'+index)), Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2", With: inputs.Build()}})
	}
	out, err := Run(pipeline, stepsMapper{})
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range out.Fragments {
		for _, step := range fragment.Steps {
			if step.Step.If != dockerCredentialGuard {
				t.Errorf("step %s condition = %q, want %q", step.StepID, step.Step.If, dockerCredentialGuard)
			}
			for _, extra := range step.Additional {
				if extra.Step.If != dockerCredentialGuard {
					t.Errorf("additional step %s condition = %q, want %q", extra.StepID, extra.Step.If, dockerCredentialGuard)
				}
			}
		}
	}
}

func TestSetupActionSpecVectors(t *testing.T) {
	data, err := os.ReadFile(emitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: setupDotnetAction, Version: "v6.0.0", SHA: "a98b56852c35b8e3190ac28c8c2271da59106c68", RunsUsing: "node24"},
		{Name: setupNodeAction, Version: "v7.1.0", SHA: "949feb2413d6458794dcd2491c4babbbce0c15c1", RunsUsing: "node24"},
		{Name: setupPythonAction, Version: "v7.0.0", SHA: "5fda3b95a4ea91299a34e894583c3862153e4b97", RunsUsing: "node24"},
		{Name: uploadArtifactAction, Version: "v7.0.2", SHA: "cf430e030ddbb5b0abf93d22962f4752f3646cd9", RunsUsing: "node24"},
		{Name: downloadArtifactAction, Version: "v8.0.2", SHA: "9000827ccba6bdab643e8b6fd33ac0654aef8333", RunsUsing: "node24"},
		{Name: cacheAction, Version: "v6.1.0", SHA: "55cc8345863c7cc4c66a329aec7e433d2d1c52a9", RunsUsing: "node24"},
	}}
	for _, id := range []string{"EMITV-083", "EMITV-084", "EMITV-085", "EMITV-086", "EMITV-087", "EMITV-088", "EMITV-089", "EMITV-090", "EMITV-091", "EMITV-092"} {
		t.Run(id, func(t *testing.T) {
			if id == "EMITV-092" {
				t.Skip("Docker registry sequence is covered by focused credential-guard tests")
			}
			block := strings.SplitN(string(data), "#### "+id, 2)
			if len(block) != 2 {
				t.Fatalf("%s not found", id)
			}
			ado := fencedBlock(t, block[1], "yaml ado")
			gha := fencedBlock(t, block[1], "yaml gha fragment")
			pipeline, err := normalize.Pipeline(context.Background(), parse.Source("azure-pipelines.yml", []byte(ado), diag.NewCollector()), normalize.Options{RepositoryType: normalize.RepositoryGitHub})
			if err != nil {
				t.Fatal(err)
			}
			out, err := Run(pipeline, stepsMapper{lock: lock})
			if err != nil {
				t.Fatal(err)
			}
			compareFragment(t, model.Seq(stepGotSteps(pipeline, out)...), model.Seq(stepWantSteps(t, gha)...))
		})
	}
}

func TestDotnetRejectsShellSyntax(t *testing.T) {
	for _, value := range []string{"a.csproj;id", "a.csproj&&id", "a|id", "a`id`", "a>f", "a#b", "{a,b}", "a\tb", "a\nid", "-p:X=1", "$(x)", "a'b"} {
		if dotnetProject(value) {
			t.Errorf("project %q accepted", value)
		}
		if safeDotnetArguments("-o "+value) && value != "a\tb" && value != "a\nid" {
			t.Errorf("argument %q accepted", value)
		}
	}
	if !dotnetProject("src/My.App/app_1-x.csproj") {
		t.Error("plain project rejected")
	}
}

func TestDockerPriorLoginTreatsAnyEarlierTaskAsALogin(t *testing.T) {
	job := ir.Job{Steps: []ir.Step{
		{Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "AzureCLI"}},
		{Kind: ir.StepAction},
	}}
	if !dockerPriorLogin(job, 1) {
		t.Fatal("an earlier task must block the Docker build mapping")
	}
	if dockerPriorLogin(job, 0) {
		t.Fatal("the step itself is not an earlier login")
	}
}

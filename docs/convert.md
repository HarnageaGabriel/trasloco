# Convert an Azure Pipeline (preview)

`trasloco convert` turns one Azure Pipelines YAML file into a GitHub Actions
workflow plus a JSON conversion report.

> [!WARNING]
> **Preview.** Only the first conversion slice is implemented. Anything outside
> that slice becomes an explicit placeholder, a dropped-node disposition or a
> diagnostic; it is never a silent drop. Review the emitted workflow before
> enabling it, and do not run `convert` concurrently with other tools that edit
> the same files.

The command reads one Azure Pipelines file, runs the full front end (parse,
template expansion, variables, normalize, validate) and emits the subset
covered by the GitHub Actions emitter specification
([emit-gha.md](spec/emit-gha.md), section 1.1):

| Converts today | |
|---|---|
| Workflow | `name`, `on`, top-level `permissions`, workflow `env`, `jobs` |
| Triggers | `push` and `pull_request`, including branch, tag and path include/exclude; exact UTC `always: true` schedules without filters; manual dispatch |
| Jobs | `needs`, `name`, `runs-on` from hosted-image requirements, `timeout-minutes`, `continue-on-error`, job `env`; explicit literal matrix/parallel subsets; simple `runOnce` deployment jobs with literal environments |
| Steps | `run`/`script` with `bash`, `pwsh`, `powershell`, `cmd`; checkout of `self`; `NodeTool@0`, `UsePythonVersion@0`, SDK-only `UseDotNet@2`, safe literal `DotNetCoreCLI@2` restore/build/test/publish commands, build-only `Docker@2`, `Cache@2` with literal keys, safe file-pattern hashing, relative paths and restore prefixes, current-run `DownloadPipelineArtifact@1/@2`, `PublishPipelineArtifact@1` and container `PublishBuildArtifacts@1` with supported literal inputs; step `env`, `working-directory`, `timeout-minutes`, `continue-on-error`, `name` |
| Variables | literal non-secret variables to `env`; secret references as `${{ secrets.NAME }}` in step `env` |
| Conditions | `success()`, `failure()`, `always()`, `cancelled()`, `and`/`or`/`not`, `eq`/`ne`, `contains`/`startsWith`/`endsWith` over literal variables |

Everything else (task/action and catalog steps other than the supported setup,
cache, artifact, Docker build and other mapped tasks, opaque matrix or
parallel strategies, containers, services, non-simple deployment jobs and
environments,
job outputs, reusable workflows, `concurrency`, variable groups, opaque
conditions and the remaining out-of-scope features in section 1.2 of
[emit-gha.md](spec/emit-gha.md)) is recorded rather than converted: a task step
with no catalog mapping becomes a failing placeholder step, a dropped node
carries a diagnostic that names it, and an approximated node keeps its grade in
the report. The emitter never re-implements naming: job IDs, workflow file
names and secret names follow [naming.md](spec/naming.md).

## Usage

```sh
trasloco convert <file> [--out <dir>] [--report <path>|-] [--strict]
                         [--fail-on manual|warning] [--target-visibility public|private|unknown]
                         [--allow-permission-widening]
```

- `--out` default: `output.dir` from the config, otherwise `out`.
- The workflow is written under `--out` at the repository-relative path the
  emitter chose (`.github/workflows/<file>`).
- The report is written to `<out>/trasloco-convert-report.json` unless
  `--report` overrides it. `--report -` writes the JSON report to stdout.
- Existing files are never overwritten.
- Diagnostics always go to stderr; stdout carries a one-line summary (`text`),
  or the report under `--output json|jsonl`.
- The text summary reports fidelity (`converted`, `approximated`, `manual`) and
  disposition kind (`emitted`, `default`, `placeholder`, `dropped`, `carried`)
  counts. These dimensions overlap by design: fidelity describes semantic loss,
  while disposition describes what the emitter did with the node.
- `--strict` refuses the workflow file when an error-severity diagnostic was
  reported; the file-less result then fails the run.
- `--fail-on manual|warning` returns exit 5 when the threshold is exceeded,
  without changing any stored severity.
- `--target-visibility` and `--allow-permission-widening` set the emitter's
  permission policy; widening is refused by default.

## Example

Save this pipeline as `azure-pipelines.yml`:

```yaml
trigger: [main]
pool:
  vmImage: ubuntu-latest
steps:
  - script: echo hello
    displayName: Say hello
  - task: CopyFiles@2
    inputs:
      Contents: '**'
      TargetFolder: $(Build.ArtifactStagingDirectory)
```

Convert it:

```sh
trasloco convert azure-pipelines.yml --out out
```

Real output (preview), diagnostics on stderr, summary on stdout:

```text
info: azure-pipelines.yml:1:1: TRL-CONV-0004: default PR trigger: pull request validation for all branches (repository type unknown)
info: azure-pipelines.yml:1:1: TRL-CONV-0004: omitted timeout on a Microsoft-hosted job is materialized as 60 minutes (VERIFY-12)
info: azure-pipelines.yml:10:21: TRL-CONV-0009: undeclared Azure macro is retained with unresolved classification (VERIFY-22)
info: azure-pipelines.yml:1:1: TRL-CAT-0006: Image alias pinned from catalog date
info: azure-pipelines.yml:1:1: TRL-EMIT-0001: Invalid target combination prevented
warning: azure-pipelines.yml:1:1: TRL-CONV-0003: Construct requires manual conversion
warning: azure-pipelines.yml:7:5: TRL-CAT-0001: Task or action not in catalog
converted -> out/.github/workflows/azure-pipelines.yml
coverage: 5 converted, 5 approximated, 2 manual; 8 emitted, 1 default, 2 placeholder, 1 dropped, 0 carried
report: out/trasloco-convert-report.json
```

The `script` step converts exactly; the `CopyFiles@2` task has no catalog
mapping yet, so its step becomes a placeholder that fails with
`TRL-CONV-0003` instead of being dropped. The emitted
`out/.github/workflows/azure-pipelines.yml` (review before enabling):

```yaml
# Generated by trasloco. Review before enabling.
name: azure-pipelines
on:
  push:
    branches:
      - main
  pull_request:
permissions: {}
jobs:
  _default:
    name: Default
    permissions: {}
    runs-on: ubuntu-24.04
    timeout-minutes: 60
    steps:
      - name: Checkout self
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - name: Say hello
        shell: 'bash --noprofile --norc {0}'
        run: echo hello
      - shell: bash
        run: |
          echo "::error::trasloco: manual conversion required (TRL-CONV-0003)"
          exit 1
```

## Report

`trasloco-convert-report.json` has `schemaVersion: 1` and is byte-stable for
the same input and options:

| Field | Meaning |
|---|---|
| `files[]` | Per-input outcome: `input`, emitted `output` and `sha256`, `strict`, `blocked`, `noFile`, sorted `dispositions[]` (`id`, `kind`, `fidelity`) and the full `diagnostics[]` |
| `diagnostics[]` | Per-code `severity` and `count`, sorted by code; never carries secret values |
| `requiredSecrets[]` | Sorted secret **names** the workflow references (never values) |
| `dispositions[]` | Count per disposition kind: `emitted`, `carried`, `placeholder`, `dropped`, `default` |
| `totals` | `converted`, `approximated`, `manual`, plus the `placeholders`, `dropped` and `carried` breakdown |

`converted + approximated + manual` equals every disposition exactly once.
Node-level fidelity is defined in [emit-gha.md](spec/emit-gha.md), section 2.3.

## Exit codes

`convert` takes exactly one input, so it never returns 2 (partial). Codes follow
[exit-codes.md](spec/exit-codes.md):

| Code | Meaning for `convert` |
|---:|---|
| 0 | Conversion completed; manual placeholders may remain (the example above). |
| 1 | Operational error, or an error-severity diagnostic; also a refused or file-less output under `--strict`. Exit 1 wins over exit 5. |
| 5 | `--fail-on manual` or `--fail-on warning` threshold exceeded. |
| 64 | Invalid invocation: bad flag value, input outside the current directory, or invalid report schema input. |
| 130 | User cancelled the run. |

Exit 0 does not mean the workflow is ready to run: it means every construct was
either converted or recorded. Inspect `totals.manual`, the placeholder steps and
the diagnostics before enabling it.

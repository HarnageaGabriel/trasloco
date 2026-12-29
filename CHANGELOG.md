# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- Added offline `trasloco audit <dir>` reporting conversion fidelity,
  placeholders, retired tasks, required secret names, totals, and readiness.
- GitHub Actions conditions now translate Azure `Build.SourceBranch` comparisons
  (including both member and indexed spellings) to the exact `github.ref`
  context; unsupported status/dependency cases remain placeholders (#192).
- GitHub Actions conditions now map exact `Build.Reason` event values and
  `in`/`notIn` over `Build.SourceBranch`; `Build.SourceBranchName` remains an
  explicit placeholder because GitHub has no exact last-path-segment equivalent (#192).
- Added producer-verified converter and variable-evaluator diagnostic examples and regenerated diagnostic documentation (#75).
- GitHub Actions emission now maps the registry-free `Docker@2` `command: build`
  subset to `docker build` with diagnostics for omitted Azure image labels and
  the default tag difference; registry service connections, other commands and
  jobs with a possible earlier registry login stay placeholders (#189).
- GitHub Actions emission now maps simple `runOnce` deployment jobs with a
  literal environment and plain deploy steps to jobs with `environment:`;
  unsupported deployment strategies and hooks remain placeholders.
- Added test-verified diagnostic examples for selector syntax, matching, and endpoint errors.
- GitHub Actions emission now converts the safe explicit Azure job strategy
  subset (`matrix`, `maxParallel`, and normalized `parallel`) with fail-fast
  disabled and matrix values projected into step-visible environment variables.
- GitHub Actions emission now maps exact UTC `always: true` schedules and manual dispatch triggers, while retaining diagnostics for filtered/change-only schedules and unsupported resource triggers.
- GitHub Actions emission now fails closed for explicit Azure stage conditions
  by placeholdering every job in the affected stage; job and step conditions
  continue to use only the documented exact expression subset.
- Implemented optional AES-256-GCM response-cache encryption for
  `output.encryptCache`, keyed by `TRASLOCO_CACHE_KEY`.

- `trasloco convert` text output now includes deterministic fidelity and
  disposition coverage counts for each run.
- Added `trasloco catalog test` to run the modernization catalog vectors with
  stable text and JSON/JSONL reports.
- Added `trasloco catalog coverage`, with stable text and JSON reports for
  conversion mappers and modernization support per task major.
- Added deterministic `trasloco catalog search` lookup by task name, major, or GUID alias with text and JSON output.
- Diagnostic pages for TRL-CONV-0001, 0003, 0004 and 0005 plus the applicable TRL-MOD, TRL-PARSE, TRL-EXPR and TRL-TPL codes now include test-verified real examples (#75).

### Added

- Added offline `trasloco report <result.json>...` rendering for convert and
  modernize results, with deterministic Markdown or JSON output.

- Added a fake-provider HTTP conformance harness covering pagination, transient
  retries, authentication, and credential-free cross-origin redirects (#206).
- Added the context-aware `internal/repomigrate` interface and deterministic
  `none` strategy for repository-content migrations.

- Added the internal v1 plan model with strict parsing, RFC 8785 JCS digests,
  and deterministic source/target precondition comparison (#207).
- `trasloco init [path]` creates a minimal credential-free configuration file
  without overwriting an existing file.

- Added the deterministic selector grammar package, including inclusion, exclusion,
  selection-file loading, stable-ID matching, and selector diagnostics (#208).
- Added internal parsing and validation for directional `identities.yaml` mappings, including stable locators, purposes, endpoint aliases, and ambiguity checks.

- Configuration files are limited to 20 MiB, and diagnostics no longer echo credential names.
- `trasloco config validate [path]` validates a configuration file against the
  embedded schema and semantic rules without printing values from the file.

- `trasloco convert` maps literal, shell-safe Azure Pipelines `NuGetCommand@2`
  `restore` tasks on GitHub-hosted Windows runners to `nuget restore`; other
  runners, commands, service connections, internal and external feeds and unsafe
  or dynamic values remain explicit placeholders.

- `trasloco convert` maps a conservative literal and file-pattern subset of
  Azure Pipelines `Cache@2` to pinned `actions/cache`; unsupported inputs and
  unsafe key/path values remain explicit placeholders.

- `trasloco convert` maps literal SDK `UseDotNet@2` tasks to pinned
  `actions/setup-dotnet` and a conservative literal subset of `DotNetCoreCLI@2`
  to `dotnet` run steps; unsupported task defaults and inputs remain explicit
  placeholders.

- `trasloco convert` maps literal-path Azure Pipelines artifact tasks to pinned
  `actions/upload-artifact` and `actions/download-artifact`; cross-run,
  file-share and dynamic-path forms remain explicit placeholders.

- `trasloco convert` maps Azure Pipelines `NodeTool@0` and `UsePythonVersion@0`
  to the pinned `actions/setup-node` and `actions/setup-python` actions when
  their supported inputs are literal; unsupported inputs remain explicit
  placeholders.

- A build-only Azure DevOps VSIX task wrapping `trasloco modernize`; it is not
  published to the Visual Studio Marketplace (#131).
- `modernize --github-org <org>` and `modernize --ado-org <org> --ado-project
  <project>` enumerate and check organization repositories without a list file:
  GitHub forks and archived repositories are skipped unless `--include-forks` /
  `--include-archived` are set, results are sorted, and `--max-repos` (default
  200) caps the run. Tokens come only from `GH_TOKEN` / `GITHUB_TOKEN` and
  `AZURE_DEVOPS_EXT_PAT`, are never reported or placed in clone URLs, and reach
  git only through per-process, host-scoped `http.extraheader` configuration;
  API clone URLs must be HTTPS on the provider host. The mode is
  read-only and refuses `--write` (#130).

### Fixed

- `modernize` now fails closed for legacy Xcode destinations and temporary
  Apple-certificate passwords, preserves optional PublishSymbols defaults, and
  reports Packer string defaults correctly (#76).
- `modernize` now preserves legacy .NET restore arguments, rejects unsupported
  legacy commands, and retains Gradle's old Sonar plugin default (#76).

- `modernize` reports Unicode code point columns, matching `diag.Source`, for
  findings in files the YAML parser rejects instead of byte offsets (#87).

## [0.2.4] - 2026-12-27

### Fixed

- The release workflow no longer fails while publishing the Homebrew formula
  and the Scoop manifest, so `brew install HarnageaGabriel/tap/trasloco` and
  `scoop install trasloco` work from this release. v0.2.3 shipped the same
  binaries without those two package files.

## [0.2.3] - 2026-12-27

### Added

- `modernize --diff` prints a unified diff of exactly the rewrites `--write`
  would make and touches no files, so teams can review the change first and CI
  can post it on a pull request. It reuses the same rewrite engine, is mutually
  exclusive with `--write`, and uses the `--check` exit-code rules (#74).
- Published JSON Schema for the modernize report v1
  (`schemas/report/modernize-v1.schema.json`), validated against real output in
  tests (#126).
- `modernize` groups results per input path for multi-repo scans: the JSON
  report gains a `roots` array (scanned files, actionable findings, pass/fail
  per root) and the text summary lists each root when there is more than one.
  The aggregate exit code is unchanged (#129).
- `modernize --repos-file <file>` shallow-clones and checks the repositories
  listed in a file (one clone URL or GitHub `owner/repo` per line, `#` comments
  ignored), with per-repository failure isolation and file-order results. The
  mode is read-only; `--write` is refused (#130).
- `trasloco convert <file>` (preview): converts one Azure Pipelines YAML file to
  a GitHub Actions workflow plus a JSON conversion report. Unsupported
  constructs become explicit placeholders or diagnostics.
- Homebrew formula (`brew install HarnageaGabriel/tap/trasloco`, macOS and Linux)
  and Scoop manifest for Windows, published by GoReleaser with each release
  and pinned by archive checksum (#71).
- `trasloco convert` emits the verified subset of Azure Pipelines conditions as
  GitHub Actions `if` expressions, and turns a condition outside that subset
  into an explicit placeholder with a diagnostic (#105).

### Changed

- Compile-time `${{ variables... }}` references now resolve from variables declared
  in the YAML with the correct stage, job and step scopes. Secrets, runtime-only
  values, matrix and deployment legs, and predefined variables without a known
  value keep their original text instead of becoming empty strings (#93).

## [0.2.2] - 2026-12-13

### Added

- A pre-commit hook that runs `trasloco modernize --check` (#70).
- The modernize JSON report now has a top-level `schemaVersion: 1`, with a
  documented shape and additive-only changes within version 1 (#125).
- One-command install scripts for Linux, macOS and Windows that verify release
  checksums, and the signature when cosign is available (#134).
- Catalog entries carry a per-task source link (#128).
- A weekly job checks the catalog against upstream for new deprecations (#127).

### Fixed

- Faster position lookup when a pipeline is rejected by the parser (#73).

### Changed

- Microsoft moved the Azure Pipelines task retirement date to 2026-11-24;
  the removal date (2027-03-15) is unchanged. Catalog, docs and report output
  updated to match (#140).

## [0.2.1] - 2026-10-15

### Fixed

- `modernize --check` now exits 1 when a discovered file cannot be read,
  decoded, or is too large to scan, or a scanned directory cannot be traversed,
  while retaining findings from the rest of the scan (#59).
- The GitHub Action verifies the signed checksum bundle before trusting release
  checksums, enables strict parsing by default, and removes its GitHub token from
  the trasloco child process environment (#60).
- CI uses the shared coverage-floor script, including its temporary `cache`
  exemption, instead of a divergent inline copy (#61).

### Changed

- The GitHub Action now passes `--strict` by default, so an Azure Pipelines file
  that cannot be parsed fails the run; set `strict: false` for the previous
  behavior (#60).

## [0.2.0] - 2026-10-13

### Added

- `modernize --write` rewrites class A/B tasks behind fail-closed guards and
  reports class C/D tasks without editing them. Unchanged files are not
  touched, permission bits are kept, and symlinks and UTF-16 files are skipped.
  Add `--check` to exit 5 when findings remain. Works with text, JSON and SARIF
  output. Do not run it while other tools edit the same files.

### Changed

- With `--write`, every reported line and column refers to the file as it is on
  disk after the run (#48). Rewritten steps print as
  `path:line:col  CopyFiles@1 -> CopyFiles@2  [rewritten]`, with the pinned,
  renamed or dropped inputs of class B steps listed below. A step that was not
  rewritten and is still reported by `--check` appears once, with the reason
  the rewrite was refused. JSON findings gain `rewriteNotes` for that reason.
- When a remaining finding covers a step, `TRL-MOD-0003`, `0004`, `0005`,
  `0006`, `0009` and `0010` no longer appear separately in JSON `diagnostics`
  or SARIF `results`; the reason becomes a `rewriteNotes` entry of the finding
  (SARIF: `properties.rewriteNotes` and the result message).
- If the rewrite self-check fails, the original file is left untouched and the
  exit code is 1. ACLs, extended attributes and Windows alternate data streams
  are not preserved on replacement.

## [0.1.1] - 2026-10-13

### Changed

- `PackerBuild@0` and `ServiceFabricUpdateAppVersions@1` are now reported as
  replacements with input changes instead of manual migration and drop-in
  replacement, following the approved rewrite rules.

### Fixed

- The GitHub Action resolves `@vMAJOR` across every page of releases.
- `modernize --check` reads UTF-16 YAML files without a byte order mark
  (Latin-range text) instead of skipping them.

## [0.1.0] - 2026-10-12

### Added

- First public release of the trasloco CLI.
- `modernize --check` detection for actionable retired Azure Pipelines tasks.
- Cross-platform archives, checksums, SPDX JSON SBOMs, keyless signatures, and
  SLSA build provenance.
- The `trasloco modernize` composite GitHub Action for pull-request checks and
  optional SARIF upload.

# Offline audit

`trasloco audit <dir>` is a read-only, offline inventory of Azure Pipelines
YAML files below one directory. It does not load migration configuration, call
Azure DevOps, GitHub, or any other network service, and never writes below the
scanned directory. Online inventory is not implemented.

When a scanned pipeline uses the predefined Azure condition variable
`variables['Build.SourceBranch']` or `variables.Build.SourceBranch`, the GitHub
Actions emitter maps it to `github.ref`. The complete condition mapping is in
[emit-gha.md](emit-gha.md#510-conditions).

## Inputs and traversal

The argument is one existing local directory. `.git`, `node_modules`, and
`vendor` directories are skipped. Symbolic links are skipped rather than
followed. Only `.yml` and `.yaml` files are read, in slash-normalized
repository-relative path order. Each file is bounded by the local filesystem
reader's size limit; an unreadable or oversized file fails the audit.

## Output

Text is the default. `--output json` writes the versioned object described by
`schemas/audit-v1.schema.json`; `jsonl` writes that same object on one line.
Arrays are never null and all paths, findings, and names are deterministic.

The object contains:

* `files`: one entry per YAML file, with `path`, `convert`, and `modernize`.
* `convert.emitted`: whether `engine.Convert` produced a workflow file.
* `convert.approximated` and `convert.placeholders`: counts from the conversion
  report's fidelity and placeholder dispositions.
* `convert.requiredSecrets`: sorted secret NAMES only; secret values are never
  collected or reported.
* `modernize.retiredTasks`: the existing modernize findings, including task,
  class, location, and action.
* `totals`: sums of the per-file facts and the union of required secret NAMES.
* `readiness`: `ready`, `needs-review`, or `blocked`.

## Readiness

Readiness is derived only from the facts in this report:

* `ready`: every file emitted, with zero approximations, placeholders, retired
  tasks, and required secret NAMES.
* `needs-review`: every file emitted and no required secret NAMES or
  placeholders, but at least one approximation or retired task exists.
* `blocked`: a file was not emitted, a placeholder exists, or a required secret
  NAME exists. These facts require a human decision before migration.

An empty directory is `ready`. Operational errors prevent a report from being
complete and return exit code 1; findings alone return exit code 0, consistent
with `docs/spec/exit-codes.md`.

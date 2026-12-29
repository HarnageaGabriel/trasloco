# Task catalog

The catalog is versioned factual input to pipeline conversion. Version 1 has
five document kinds: generated Azure Pipelines task facts, the official task
retirement list, reviewed task-modernization guidance, hand-written mappings,
and a GitHub Actions lock. Every file
is validated against `schemas/catalog/v1.schema.json` before it is indexed.

Generated task facts come from `microsoft/azure-pipelines-tasks` commit
`f1962f12fac2899b5d689967dda0d25523cc3ec4` under its MIT license. The generator
copies identifiers, versions, input names/aliases/types/defaults/option keys,
visibility and group facts, lifecycle flags, and execution handler names. It
never copies labels, descriptions, or help prose. Overlong defaults are marked
as omitted rather than copied into the repository.

## Reproducible generation

Run these commands from the repository root in a networked environment. Set
`GITHUB_TOKEN` to avoid anonymous GitHub API limits. Outputs are sorted and do
not contain timestamps.

```text
go run ./tools/catalog-gen tasks
go run ./tools/catalog-gen retirement
go run ./tools/catalog-gen actions
```

`tasks` reads the pinned Git tree and task blobs. For an offline checkout of
that exact commit, `tasks --src PATH` reads `PATH/Tasks/*/task.json`.
`retirement` reads the Microsoft task-retirement page and records its source
URL plus the announced 2026-11-24 retirement and 2027-03-15 removal dates; use
`--src PAGE.html` to reproduce from a saved page. `actions` enumerates stable
semantic-version tags through the Git API, dereferences annotated tags, pins
the commit, and reads `action.yml` (or `action.yaml`). Actions whose
`runs.using` is not `node24`, `composite`, or `docker` are recorded in the
rejected section, never in the usable lock.

The generated files checked in under `catalog/` were refreshed on 2026-12-13;
the task source remains pinned to the commit above. Regeneration requires a
networked environment and the commands above. The maintainer must review the
complete generated diff before accepting it, including confirming that task
facts remain prose-free and that no generated YAML was edited by hand.

## Lookup behavior

Task names, GUIDs, input names, and aliases are case-insensitive. Official task
aliases may share a GUID; a bare GUID deterministically resolves to the
lexically first task name. A reference may include a major (`TaskName@2`).
`LatestMajor` selects the greatest major
that is neither preview, deprecated, nor present in the retirement list.
Mapping files are loaded in lexical path order and must reference existing task
majors and inputs whenever generated task facts are present.

`trasloco catalog search <name|name@major|GUID>` selects a task
case-insensitively. A bare name or GUID selects the highest major that is not
preview, deprecated, or retired; `name@major` selects that exact major. Text
output is the canonical `Name@major (GUID)` line. JSON and JSONL output use the
stable object `{"name":"...","id":"...","major":N}`. No match is an
error (exit code 1) with the message `catalog search: no task matched "<ref>"`.

`catalog/azure-pipelines/modernize.yaml` is the machine-readable source for
retired-task classes and user guidance. It cites the approved modernization
specification and source URLs, and is indexed case-insensitively by task name
and major. Loading checks one-to-one agreement with the retirement catalog and
that built-in replacement task majors exist in the generated task catalog.

Hand-written mappings cite a `source`, declare fidelity and conditions, map
inputs explicitly, and contain at least one inline test case. Unknown fields,
duplicate names/majors, invalid runtimes, and dangling mapping references
produce `TRL-CAT-0004` or `TRL-CAT-0005` diagnostics.

`trasloco catalog coverage` reports one disposition for every cataloged task
major. A task/version recognized by a GitHub Actions convert mapper (or with a
hand-written mapping) is `convert`; an executable class A/B modernization
program is `modernize`; a class C/D program is `manual`; and a task major with
neither is `unsupported`. Text and JSON task arrays are sorted by task name and
major.

`trasloco catalog test` runs the 95 `MODV-*` modernization vectors through the
same rewrite engine used by the Go tests. Text success is `catalog tests passed:
N`; failures name the task and vector. JSON and JSONL emit one stable report
object with `valid`, `total`, `passed`, and `failures` fields. A clean run exits
0; mixed vector results exit 2; an all-failing run exits 1.

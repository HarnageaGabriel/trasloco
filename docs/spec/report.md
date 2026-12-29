# Offline report rendering

`trasloco report <result.json>...` reads only existing `convert` and
`modernize` JSON result files. It never contacts a provider or reads the
configuration. The default `--output text` is deterministic Markdown; JSON
output is a versioned envelope described by `schemas/report/report-v1.schema.json`.

Inputs are limited to 10 MiB, must have `schemaVersion: 1`, and are decoded
with unknown fields rejected. A result kind must be `convert` or `modernize`.
Rendered strings are redacted and escaped for Markdown tables and links.

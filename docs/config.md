# Configuration validation

Use `trasloco init [path]` to create a minimal credential-free configuration.
The path defaults to `--config`, then `trasloco.yaml`; existing files are never
overwritten. The generated file contains only `version: 1` and passes validation.

Use `trasloco config validate [path]` to validate one configuration file
against the embedded schema and the semantic rules in `internal/config`.

When `path` is omitted, the command uses `--config`, then `TRASLOCO_CONFIG`,
then `trasloco.yaml`. Environment variables and command-line configuration
overrides are not merged into this check. A successful check prints `valid:`
and the selected path.

Invalid configuration diagnostics are written to stderr with field paths, for
example `source.auth: method "token" requires exactly one of tokenEnv or
tokenFile`. Values from the configuration file, including secret values, are
never printed.

Exit codes:

- `0`: the file is valid.
- `64`: the file is missing, cannot be parsed, or fails schema/semantic
  validation; this also covers invalid command syntax.

Files larger than 20 MiB are rejected.

When `output.encryptCache` is true, `TRASLOCO_CACHE_KEY` is required and must
be base64 encoding of exactly 32 random bytes. The key is never stored, logged,
or echoed; a missing or malformed key is a configuration error.

With encryption enabled, the response cache uses AES-256-GCM. This protects
cached response contents at rest; it does not change the cache directory or
share the key between processes.

Processes sharing a cache directory must use the same encryption mode. A
still-running process using the other mode can recreate its cache files after a
mode switch.

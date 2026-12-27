# Install and verify trasloco

Release archives contain one static binary plus `LICENSE`, `NOTICE`, and
`README.md`. Choose the archive for your operating system and architecture on
the [releases page](https://github.com/HarnageaGabriel/trasloco/releases).

## Quick install

The install scripts download the latest release (or `TRASLOCO_VERSION`), verify
the archive's SHA-256 against `checksums.txt`, and, when `cosign` is on `PATH`,
verify the checksums signature before extracting. When `cosign` is not on
`PATH`, the scripts print a warning and rely on TLS only.

Linux and macOS, into `~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/HarnageaGabriel/trasloco/main/scripts/install.sh | sh
```

Pin a release or choose the destination with environment variables:

```sh
curl -fsSL https://raw.githubusercontent.com/HarnageaGabriel/trasloco/main/scripts/install.sh \
  | TRASLOCO_VERSION=v0.2.4 TRASLOCO_INSTALL_DIR="$HOME/bin" sh
```

Windows, into `%LOCALAPPDATA%\trasloco\bin` (the script prints how to add it to
`PATH`):

```powershell
irm https://raw.githubusercontent.com/HarnageaGabriel/trasloco/main/scripts/install.ps1 | iex
```

The scripts cover Linux, macOS, and Windows on amd64 and arm64. Read the script
before running it; use [Download and verify](#download-and-verify) below when
you need the full signed-checksum and attestation verification.

`TRASLOCO_BASE_URL` overrides the GitHub release download base and is used only
by `scripts/install_test.sh`. It is not part of the supported install interface;
the scripts warn on stderr when it is set, because verification then trusts that
host.

## Homebrew and Scoop

From v0.2.4, trasloco is also published to a Homebrew tap and a Scoop
bucket. Homebrew works on macOS and Linux:

```sh
brew install HarnageaGabriel/tap/trasloco
```

Windows, with [Scoop](https://scoop.sh):

```powershell
scoop bucket add trasloco https://github.com/HarnageaGabriel/scoop-bucket
scoop install trasloco
```

Both pin the release archive by its SHA-256 checksum. For the full
signed-checksum and attestation verification, use
[Download and verify](#download-and-verify).

### Maintainer: publishing token

The release workflow pushes the Homebrew formula to `HarnageaGabriel/homebrew-tap`
and the Scoop manifest to `HarnageaGabriel/scoop-bucket` using a fine-grained
personal access token stored as the repository secret `TAP_GITHUB_TOKEN`:

1. Create a fine-grained personal access token (GitHub: Settings → Developer
   settings → Fine-grained tokens) scoped to exactly those two repositories,
   with Repository permissions → Contents: Read and write.
2. Store it in `HarnageaGabriel/trasloco`: Settings → Secrets and variables →
   Actions → new repository secret `TAP_GITHUB_TOKEN`.

When the secret is absent, the release still succeeds and skips the tap and
bucket uploads.

## Download and verify

The examples use `v0.2.4` on Linux amd64. Change both variables for another
release or platform.

```bash
set -euo pipefail

version=v0.2.4
archive=trasloco_0.2.4_linux_amd64.tar.gz
base=https://github.com/HarnageaGabriel/trasloco/releases/download/$version
curl -fLO "$base/$archive"
curl -fLO "$base/checksums.txt"
curl -fLO "$base/checksums.txt.sigstore.json"
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/HarnageaGabriel/trasloco/.github/workflows/release.yml@refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
checksum_line=$(awk -v file="$archive" '
  ($2 == file || $2 == "*" file) { count++; line = $1 "  " file }
  END { if (count == 1) print line; else exit 1 }
' checksums.txt)
printf '%s\n' "$checksum_line" | sha256sum -c -
gh attestation verify "$archive" --repo HarnageaGabriel/trasloco
tar -xzf "$archive"
./trasloco version
```

`gh attestation verify` needs `gh auth login` or a `GH_TOKEN` environment
variable.

On macOS, use `shasum` and the same order (all verification before extracting):

```bash
set -euo pipefail

version=v0.2.4
archive=trasloco_0.2.4_darwin_arm64.tar.gz
base=https://github.com/HarnageaGabriel/trasloco/releases/download/$version
curl -fLO "$base/$archive"
curl -fLO "$base/checksums.txt"
curl -fLO "$base/checksums.txt.sigstore.json"
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/HarnageaGabriel/trasloco/.github/workflows/release.yml@refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
checksum_line=$(awk -v file="$archive" '
  ($2 == file || $2 == "*" file) { count++; line = $1 "  " file }
  END { if (count == 1) print line; else exit 1 }
' checksums.txt)
printf '%s\n' "$checksum_line" | shasum -a 256 -c -
gh attestation verify "$archive" --repo HarnageaGabriel/trasloco
tar -xzf "$archive"
./trasloco version
```

Windows archives are ZIP files. In PowerShell, verify `checksums.txt` with
`cosign verify-blob --bundle checksums.txt.sigstore.json` (same identity and
issuer flags as above), compare `Get-FileHash` only with the exact archive entry,
run `gh attestation verify`, and only then expand the archive:

```powershell
$ErrorActionPreference = 'Stop'
$version = 'v0.2.4'
$archive = 'trasloco_0.2.4_windows_amd64.zip'
$base = "https://github.com/HarnageaGabriel/trasloco/releases/download/$version"
Invoke-WebRequest "$base/$archive" -OutFile $archive
Invoke-WebRequest "$base/checksums.txt" -OutFile checksums.txt
Invoke-WebRequest "$base/checksums.txt.sigstore.json" -OutFile checksums.txt.sigstore.json
cosign verify-blob --bundle checksums.txt.sigstore.json `
  --certificate-identity "https://github.com/HarnageaGabriel/trasloco/.github/workflows/release.yml@refs/tags/$version" `
  --certificate-oidc-issuer https://token.actions.githubusercontent.com `
  checksums.txt
if ($LASTEXITCODE -ne 0) { throw 'cosign verification failed' }
$entryHashes = @(
  foreach ($line in Get-Content checksums.txt) {
    if ($line -match '^([0-9a-fA-F]{64}) [ *](.+)$' -and $Matches[2] -ceq $archive) {
      $Matches[1]
    }
  }
)
if ($entryHashes.Count -ne 1) {
  throw "checksums.txt must contain exactly one SHA-256 entry for $archive"
}
$actual = (Get-FileHash -Algorithm SHA256 $archive).Hash
if ($actual -ine $entryHashes[0]) {
  throw "SHA-256 verification failed for $archive"
}
gh attestation verify $archive --repo HarnageaGabriel/trasloco
if ($LASTEXITCODE -ne 0) { throw 'attestation verification failed' }
Expand-Archive $archive -DestinationPath .
.\trasloco.exe version
```

Every archive also has an SPDX JSON SBOM beside it.

## Check Azure Pipelines

The command accepts files or directories. It exits 5 when `--check` finds an
actionable retired task, 0 when none remain, 64 for invalid usage, and 1 for an
I/O error. With `--check` or `--write`, any discovered file that cannot be read,
decoded, or is too large to scan, or any directory that cannot be traversed,
makes the scan incomplete and exits 1; findings from files that were scanned are
still reported. A parse failure also exits 1 with `--strict`. Exit 1 takes
precedence over exit 5.

```sh
trasloco modernize --check --format text -- .
```

To preview the rewrites `--write` would make without touching any file, use
`--diff`. It prints a git-style unified diff (paths relative to the scan root)
that applies with `git apply -p1`, reuses the same rewrite engine, and is
mutually exclusive with `--write`. Its exit code follows the `--check` rules:
5 when actionable retired tasks are found, 0 when none remain.

```sh
trasloco modernize --diff -- . | git apply -p1
```

To check several repositories without cloning them yourself, list one clone URL
or GitHub `owner/repo` per line in a file (blank lines and `#` comments are
ignored). Accepted values are `https://`, `ssh://`, scp-like `user@host:path`,
local filesystem paths and `owner/repo`; `file://` and other schemes, transport
helpers (`::`) and URLs with a query or fragment are refused. Each repository is
cloned into a temporary directory without checking out a work tree, scanned and
removed afterwards; only regular `.yml`/`.yaml` blobs are read, LFS and filters
do not run, and a per-repository timeout applies. Credentials embedded in a URL
never appear in reports, and HTTPS credential helpers still work. A repository
that cannot be cloned is reported as failed and the others still run.
Per-repository results use the userinfo-free line as the root label, in file
order. The mode is read-only and refuses `--write`.

```sh
cat >repos.txt <<'EOF'
# GitHub shorthand
HarnageaGabriel/trasloco
# full URL or local path
https://github.com/example/pipelines.git
EOF
trasloco modernize --check --repos-file repos.txt
```

To enumerate repositories directly, use `--github-org <org>` or
`--ado-org <org> --ado-project <project>`; both are mutually exclusive with
positional paths, `--repos-file` and `--write`. GitHub enumeration skips forks
and archived repositories unless `--include-forks` or `--include-archived` is
given, results are sorted deterministically, and `--max-repos` (default 200)
caps how many repositories are checked. Tokens are read only from `GH_TOKEN` /
`GITHUB_TOKEN` and `AZURE_DEVOPS_EXT_PAT` (never from flags): they are never
logged, never written to reports or errors, and never placed in clone URLs; git
receives them only through a per-process `http.extraheader` configuration for
the expected host. Organization clone URLs must use HTTPS and match the
provider's expected host; other URLs are skipped. A missing organization or project exits 64; authentication,
permission and rate-limit failures exit 1 without echoing the token.

```sh
trasloco modernize --check --github-org HarnageaGabriel
trasloco modernize --check --ado-org contoso --ado-project pipelines
```

This complete Azure Pipelines example pins a release, verifies the exact Linux
amd64 archive entry before extraction, and runs the check from a Bash step.
It verifies the archive against `checksums.txt` from the same release only (no
cosign or attestation); see [Download and verify](#download-and-verify) for the
full verification.

```yaml
pool:
  vmImage: ubuntu-latest

steps:
  - bash: |
      set -euo pipefail
      version=v0.2.4
      archive=trasloco_0.2.4_linux_amd64.tar.gz
      base="https://github.com/HarnageaGabriel/trasloco/releases/download/$version"
      work_dir="$(Agent.TempDirectory)/trasloco-$version"
      mkdir -p "$work_dir"
      cd "$work_dir"
      curl -fLO "$base/$archive"
      curl -fLO "$base/checksums.txt"
      checksum_line=$(awk -v file="$archive" '
        ($2 == file || $2 == "*" file) { count++; line = $1 "  " file }
        END { if (count == 1) print line; else exit 1 }
      ' checksums.txt)
      printf '%s\n' "$checksum_line" | sha256sum -c -
      tar -xzf "$archive"
      "$work_dir/trasloco" modernize --check -- "$(Build.SourcesDirectory)"
    displayName: Check retired Azure Pipelines tasks
```

Exit 5 means actionable retired tasks remain and fails the script step.

## Pre-commit

If your repository already uses [pre-commit](https://pre-commit.com/), run the
check as part of every commit:

```yaml
repos:
  - repo: https://github.com/HarnageaGabriel/trasloco
    rev: vX.Y.Z  # v0.2.4 or later; `pre-commit autoupdate` pins the latest
    hooks:
      - id: trasloco-modernize
```

The hook ships from trasloco v0.2.2 onwards, so point `rev` at
a tag published after that, or set `rev` to the latest release and let
`pre-commit autoupdate` keep it current.
The hook runs `trasloco modernize --check --` on every committed YAML file
(`types: [yaml]`). Files that are not Azure Pipelines, such as GitHub Actions
workflows or `.golangci.yml`, are ignored by default: trasloco scans the file,
finds no Azure Pipelines task references and exits 0. The hook fails when the
commit leaves actionable retired task versions: pre-commit reports it as failed
once trasloco exits 5, and passes on exit 0. Any other non-zero exit, such as
a file that cannot be read or decoded, also fails the commit.

To match the GitHub Action's default strictness, add `--strict`, so a file
trasloco cannot parse fails the commit as well:

```yaml
      - id: trasloco-modernize
        args: ['--strict', '--']
```

Any `args` you set in your `.pre-commit-config.yaml` replace the hook's
defaults, so when you pass your own arguments, keep `--` last: trasloco
checks the files that follow it.

Because the hook uses `language: golang`, pre-commit builds trasloco from source
when it first installs the hook, so Go (see [go.mod](../go.mod)) must be
installed.

## GitHub Action

The composite action downloads the runner's release archive and checksum files,
verifies the Sigstore bundle for `checksums.txt` with cosign, then verifies the
archive's SHA-256 checksum before running it. It does not perform the additional
GitHub artifact attestation check shown in [Download and verify](#download-and-verify).
The automatically provided GitHub token is used only for release API calls and
downloads and is removed from the environment before trasloco runs.
Optional SARIF upload sends the result to GitHub code scanning.

```yaml
permissions:
  contents: read

steps:
  - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
  - uses: HarnageaGabriel/trasloco@v0
    with:
      path: .
      fail-on-findings: true
```

For code-scanning annotations, grant `security-events: write` and request SARIF
upload (fork pull requests may not receive that permission):

```yaml
permissions:
  contents: read
  security-events: write

steps:
  - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
  - uses: HarnageaGabriel/trasloco@v0
    with:
      path: .
      format: sarif
      upload-sarif: true
```

Set `fail-on-findings: false` to report findings without `--check`. The optional
`strict` input defaults to `true`; set it to `false` to report pipeline parse
errors without failing. With `strict: true`, a pipeline that cannot be parsed
makes the run exit 1 and, with `format: sarif`, the SARIF file is then not
uploaded, because only complete reports (exit 0 or 5) are uploaded to code
scanning. The optional
`version` input selects an exact `vMAJOR.MINOR.PATCH` tag or a `vMAJOR` alias.
With its default empty value, the action uses its own ref: `@v0.2.4` downloads
that exact release, while `@v0` resolves the highest non-prerelease, non-draft
`v0.x.y` release through the GitHub Releases API. Branches, commit SHAs,
prerelease tags, and other refs are rejected unless `version` is set, so
when you pin the action by commit SHA also set `version: v0.2.4`. The moving `@v0` alias points to
the highest released v0 version, while `@v0.2.4` is immutable.

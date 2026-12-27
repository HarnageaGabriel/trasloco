# One-command installer for trasloco release binaries on Windows.
#
#   irm https://raw.githubusercontent.com/HarnageaGabriel/trasloco/main/scripts/install.ps1 | iex
#
# Set TRASLOCO_VERSION to pin a release and TRASLOCO_INSTALL_DIR to change the
# destination (default: %LOCALAPPDATA%\trasloco\bin). TRASLOCO_BASE_URL replaces
# the GitHub release download base and exists only for the test suite.
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Repository = 'HarnageaGabriel/trasloco'
$Binary = 'trasloco.exe'

function Fail([string]$Message) {
  Write-Error "install: $Message" -ErrorAction Stop
}

switch ("$([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture)") {
  'X64' { $Arch = 'amd64' }
  'AMD64' { $Arch = 'amd64' }
  'Arm64' { $Arch = 'arm64' }
  'ARM64' { $Arch = 'arm64' }
  default { Fail "unsupported architecture: $([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture)" }
}

$Version = $env:TRASLOCO_VERSION
if ([string]::IsNullOrEmpty($Version)) {
  $Latest = Invoke-WebRequest -UseBasicParsing -Method Head -Uri "https://github.com/$Repository/releases/latest"
  $LatestUri = if ($Latest.BaseResponse.ResponseUri) {
    $Latest.BaseResponse.ResponseUri.AbsoluteUri
  } else {
    $Latest.BaseResponse.RequestMessage.RequestUri.AbsoluteUri
  }
  $Version = ($LatestUri.TrimEnd('/') -split '/')[-1]
}
if ($Version -notmatch '^v') { $Version = "v$Version" }
if ($Version -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+') {
  Fail "invalid version: $Version (expected vMAJOR.MINOR.PATCH)"
}
if ($Version -notmatch '^v[0-9A-Za-z.+-]+$') {
  Fail "invalid version: $Version"
}
$ReleaseVersion = $Version.Substring(1)

$BaseUrl = if ($env:TRASLOCO_BASE_URL) { $env:TRASLOCO_BASE_URL } else { "https://github.com/$Repository/releases/download/$Version" }
if ($env:TRASLOCO_BASE_URL) {
  [Console]::Error.WriteLine("warning: TRASLOCO_BASE_URL is a test-only override; verification trusts $BaseUrl")
}
$Archive = "trasloco_${ReleaseVersion}_windows_${Arch}.zip"

$InstallDir = if ($env:TRASLOCO_INSTALL_DIR) { $env:TRASLOCO_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'trasloco\bin' }

$WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) ("trasloco-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $WorkDir -Force | Out-Null
try {
  $ArchivePath = Join-Path $WorkDir $Archive
  $ChecksumsPath = Join-Path $WorkDir 'checksums.txt'
  Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/$Archive" -OutFile $ArchivePath
  Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath

  $Cosign = Get-Command cosign -ErrorAction SilentlyContinue
  if ($Cosign) {
    $BundlePath = Join-Path $WorkDir 'checksums.txt.sigstore.json'
    Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/checksums.txt.sigstore.json" -OutFile $BundlePath
    & cosign verify-blob --bundle $BundlePath `
      --certificate-identity "https://github.com/$Repository/.github/workflows/release.yml@refs/tags/$Version" `
      --certificate-oidc-issuer https://token.actions.githubusercontent.com `
      $ChecksumsPath
    if ($LASTEXITCODE -ne 0) { Fail 'cosign signature verification failed for checksums.txt' }
  }
  else {
    [Console]::Error.WriteLine('warning: cosign not found; checksums.txt signature not verified (TLS only). Install cosign for full verification.')
  }

  $EntryHashes = @(
    foreach ($line in Get-Content $ChecksumsPath) {
      $line = $line.TrimEnd()
      if ($line -match '^([0-9a-fA-F]{64}) [ *](.+)$' -and $Matches[2] -ceq $Archive) {
        $Matches[1]
      }
    }
  )
  if ($EntryHashes.Count -ne 1) {
    Fail "checksums.txt has no unique SHA-256 entry for $Archive"
  }
  $Actual = (Get-FileHash -Algorithm SHA256 -Path $ArchivePath).Hash
  if ($Actual.ToLowerInvariant() -cne $EntryHashes[0].ToLowerInvariant()) {
    Fail "SHA-256 verification failed for $Archive"
  }

  $ExtractDir = Join-Path $WorkDir 'extract'
  Expand-Archive -Path $ArchivePath -DestinationPath $ExtractDir -Force
  $ExtractedBinary = Join-Path $ExtractDir $Binary
  if (-not (Test-Path -LiteralPath $ExtractedBinary)) {
    Fail "archive did not contain $Binary"
  }

  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  $Target = Join-Path $InstallDir $Binary
  Copy-Item -LiteralPath $ExtractedBinary -Destination $Target -Force

  Write-Host "Installed $Binary $Version to $Target"
  $UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (($UserPath -split ';') -notcontains $InstallDir) {
    Write-Host "Add $InstallDir to PATH, for example (this session):"
    Write-Host "  `$env:Path = `"$InstallDir;`$env:Path`""
    Write-Host "Or persist it for your user:"
    Write-Host "  [Environment]::SetEnvironmentVariable('Path', `"$InstallDir;`" + [Environment]::GetEnvironmentVariable('Path', 'User'), 'User')"
  }
}
finally {
  Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
}

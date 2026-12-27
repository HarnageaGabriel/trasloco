# Azure DevOps extension

The build-only Azure DevOps extension in `ado-extension/` provides a task that
downloads a pinned `trasloco` release for the agent, verifies the exact
SHA-256 entry in that release's `checksums.txt`, and runs `modernize --check`.
Downloads are size-limited and archives must contain only the expected regular
executable; child processes receive a minimal environment without pipeline
inputs or secrets.
SARIF reports are written to `$(Build.ArtifactStagingDirectory)` and
uploaded as build artifacts.

The VSIX is **not published to the Visual Studio Marketplace**. To sideload a
build, open Azure DevOps Organization settings, choose Extensions, then
**Browse local extensions** and select the generated `.vsix`. Set the task's
Set the required `version` input to an exact release such as `v0.2.4`.
The supported `format` values are `text` and `sarif`.

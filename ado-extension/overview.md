# trasloco for Azure DevOps

This private VSIX adds a build task that runs `trasloco modernize --check`
against an Azure Pipelines repository. The task downloads the selected release
for the agent platform and verifies its SHA-256 entry from that same release.

This extension is build-only and is **not published to the Visual Studio
Marketplace**. Install the generated `.vsix` by opening Organization settings
in Azure DevOps, selecting Extensions, and choosing **Browse local extensions**.

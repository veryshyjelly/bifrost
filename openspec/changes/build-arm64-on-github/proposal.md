# Build the Bifrost bridge (not the separately pinned provider images) on GitHub

## Why

Current builds compete with Cantor's live workloads. Keep private registry hosting and operator-controlled promotion on Cantor, but move compilation to GitHub-hosted ARM64 runners.

## What Changes

- After the existing checks on a main push, export a revision-labelled OCI candidate from the approved input set. Keep it available for one day for private pull-based transfer.
- Do not give runners registry credentials or deploy images on publication. Existing application behavior, state, and release choices are unchanged.

## Capabilities

### New Capabilities
- `hosted-image-build`: gated Linux ARM64 candidate production and transfer.

### Modified Capabilities
None.

## Impact

GitHub Actions runner minutes, transient artifact storage, and a separate read-only importer in the private infrastructure repository. No registry endpoint is exposed. No change to user-facing behavior or runtime secrets.

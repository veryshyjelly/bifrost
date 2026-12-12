## Context
The Bifrost bridge (not the separately pinned provider images) uses a private cluster-only Zot registry. The previous host build used a reviewed tree, a fixed Dockerfile hash and manual promotion.

## Goals / Non-Goals
Retain those controls and CI eligibility. Do not add GHCR, a public push endpoint, a self-hosted build runner, or any automatic rollout.

## Decisions
Use a native ARM64 BuildKit container, an explicit git archive and a one-day uncompressed artifact wrapper around compressed OCI layers. Bind the archive to the run attempt and commit. Cantor verifies the GitHub metadata, digest, platform, revision and reviewed workflow before copying with Skopeo. Local retention is separate from build credentials and must spare current and rollback pins.

## Risks / Trade-offs
Temporary storage and private runner minutes count against GitHub allowances. A failed build, exhausted disk or expired artifact requires a rerun, not an on-host fallback. Removing the job stops future exports without touching deployed images.

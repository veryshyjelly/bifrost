## Why

Each production candidate travels through a large, expiring GitHub Actions archive even when only the Go executable changed. The public bridge can reuse build layers and distribute the ARM64 image without granting the runner access to the private registry.

## What Changes

- Replace the one-day bridge archive with a public, revision-labelled Docker Hub image and a separate, reusable BuildKit cache.
- Require a checked main push, the approved recipe and tracked context, and a main-only publishing environment. Verify the public image independently, by digest, without credentials.
- Keep local mirroring, protected release decisions and deployment independent of publication. Leave the secondary lab and runtime untouched.

## Impact

Supersedes the archive transfer in `build-arm64-on-github`. Requires a Docker Hub write token in the protected GitHub environment and a matching importer policy. No schema, identity, application or delivery changes.

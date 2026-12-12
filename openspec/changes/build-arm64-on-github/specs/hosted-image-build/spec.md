# Hosted image build

## Purpose
Produce reviewable ARM64 candidates without compilation on the application host.

## ADDED Requirements

### Requirement: Gated image export
CI SHALL use GitHub-hosted ARM64 Linux for image builds, gate publication on successful existing checks for the same main push, and use an explicit tracked input list and approved Dockerfile hash. It SHALL NOT provide Zot credentials to a runner or change a deployed digest.

#### Scenario: Qualified push
- **WHEN** a main push passes checks and an image is due for a build
- **THEN** CI exports a temporary OCI archive labelled with the exact revision, leaving deployment to explicit operator review

#### Scenario: Untrusted or unsuccessful run
- **WHEN** a pull request, non-main run, failed check or unreviewed Dockerfile is encountered
- **THEN** no eligible registry candidate is published

#### Scenario: Incomplete transfer
- **WHEN** an artifact expires or fails integrity checks
- **THEN** no candidate receipt is advanced and the existing release remains usable

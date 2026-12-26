# Hosted image build

## ADDED Requirements

### Requirement: Public image and cache handoff
CI SHALL publish the ARM64 bridge and its separate build cache to Docker Hub only from the canonical protected main push after checks pass. It SHALL verify the approved Dockerfile and use only the reviewed tracked inputs, without host state, runtime secrets or private registry credentials.

#### Scenario: Qualified push
- **WHEN** the checked main revision builds on a hosted Linux ARM64 runner
- **THEN** CI publishes a single OCI image labelled with that revision and verifies its public digest, platform and label in a credential-free job
- **AND** publication does not modify any deployed image or grant deployment access

#### Scenario: Ineligible source
- **WHEN** a pull request, fork, non-main run, manual dispatch, failed check or unapproved recipe is encountered
- **THEN** CI does not publish a bridge image or write the shared cache

#### Scenario: Cold build
- **WHEN** the ARM64 cache tag does not exist
- **THEN** a qualified build can start cold and populate the separate cache for the next run

#### Scenario: Invalid handoff
- **WHEN** the public image is missing, private or inconsistent with the expected digest, architecture or revision
- **THEN** no successful promotion receipt is available and neither a tag nor a cache can substitute for it

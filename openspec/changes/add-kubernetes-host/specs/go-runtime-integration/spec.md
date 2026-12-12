## ADDED Requirements

### Requirement: Staged Kubernetes hosting
The chart SHALL separate storage initialization, provider startup and explicit
relay activation, keep account credentials in an existing Secret, and retain
independent volumes for the database, queue, browser, media and Telegram archive.

#### Scenario: Prepare a transfer
- **WHEN** an operator installs the default release in a dedicated namespace
- **THEN** PostgreSQL is available for restoration without starting Redis, paired providers or the bridge

#### Scenario: Activate after verification
- **WHEN** the operator has verified the restore and selects run
- **THEN** a single replacement bridge migrates before startup, can receive authenticated callbacks during bootstrap and mounts Telegram state read-only
- **AND** diagnostic serve never dispatches

#### Scenario: Restore Telegram webhook routing after a host change
- **WHEN** a local Bot API archive includes a previously resolved callback IP
- **THEN** the chart supplies a cluster-qualified Telegram callback distinct from the legacy address, for both setup and startup verification
- **AND** registration preserves pending updates, webhook secrets, migration evidence and the existing OpenWA callback URL

#### Scenario: Refresh behind a pending settings job
- **WHEN** only the Telegram callback address changes while an older menu or creation notice is waiting
- **THEN** the runtime keeps the original setup key, verifies each current bot locally and refreshes the callback before dispatch without waiting for the notice or repeating hosted logout

#### Scenario: Preserve or rotate the callback address
- **WHEN** the operator stops workloads for maintenance
- **THEN** the bridge Service and configured Telegram alias remain allocated across phases
- **AND** a transfer to a new cluster can select a fresh Telegram Service name without changing the OpenWA subscription

#### Scenario: Buffer a restored subscription before provider startup
- **WHEN** a restored account selects buffer after offline verification and then verify
- **THEN** authenticated durable ingress starts before the providers and remains available during diagnostics without dispatching any jobs
- **AND** failure payload retention for gateway redrive requires explicit opt-in

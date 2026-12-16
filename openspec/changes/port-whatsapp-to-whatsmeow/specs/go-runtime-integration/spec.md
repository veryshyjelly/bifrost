## MODIFIED Requirements

### Requirement: Required provider libraries

The Go bridge SHALL use `github.com/go-telegram/bot` for Telegram and exactly one selected WhatsApp adapter: `github.com/veryshyjelly/OpenWA/sdk/go` by default, or `go.mau.fi/whatsmeow` by explicit choice after approval. Both paths SHALL use applicable native features and preserve the same behavior. Unsupported selections SHALL fail closed.

#### Scenario: Provider integration

- **WHEN** a supported provider operation is implemented in Go
- **THEN** it uses the selected library while preserving the agreed behavioral contract

#### Scenario: No provider selection or invalid selection

- **WHEN** existing configuration has no selector
- **THEN** OpenWA starts with its existing configuration and no native device is opened
- **AND** an unknown explicit value instead fails before either provider starts

### Requirement: Latest stable releases

Resolve and pin the latest stable library, gateway and supported API server versions at implementation start and recheck before completion. Resolve the OpenWA SDK independently. If whatsmeow lacks a stable release, implementation SHALL stop unless the owner approves an exact reviewed Go pseudo-version, commit and checksum. Never float a branch.

#### Scenario: New upstream release

- **WHEN** a newer stable dependency release appears before port completion
- **THEN** the port updates and validates compatibility, recording the exact tested versions

#### Scenario: Candidate without a stable release

- **WHEN** the candidate is available only at untagged revisions
- **THEN** a source audit alone cannot authorize adding it as a dependency or deploying it

### Requirement: Docker Compose setup

Default Compose SHALL retain Bifrost, OpenWA, local Telegram API, Redis and one PostgreSQL instance, with persistent state/media, readiness checks, private credentials and no external OpenWA or external network prerequisite. Explicit native setup SHALL retain Bifrost, local Telegram API and PostgreSQL with isolated device state, without starting OpenWA or its Redis. Neither mode may silently switch providers.

#### Scenario: Database starts slowly

- **WHEN** Compose starts the bridge before PostgreSQL is ready
- **THEN** the bridge waits or retries readiness without discarding state or accepting undurable delivery

#### Scenario: Fresh complete stack

- **WHEN** an owner generates private configuration, fills Telegram API credentials and runs the documented startup command
- **THEN** Compose builds/starts Bifrost, OpenWA, the local Telegram API, Redis and PostgreSQL without an external OpenWA checkout
- **AND** Bifrost and OpenWA use separate databases and restricted users on one PostgreSQL instance

#### Scenario: Existing state during setup

- **WHEN** configuration is generated again or a PostgreSQL volume already contains data
- **THEN** configuration keys are not overwritten and database bootstrap does not recreate existing roles, databases or delivery state

#### Scenario: Isolated native setup

- **WHEN** a native stack is prepared for a new test account
- **THEN** no gateway, browser session or gateway-only Redis is started and no pairing or dispatch occurs during storage initialization

### Requirement: OpenWA source and persistent state

Fresh OpenWA setup SHALL build a reviewed commit of the owner-maintained veryshyjelly/OpenWA fork, preserving its media/mention patches over the upstream release base without requiring a sibling checkout. An explicit source override SHALL support local development. OpenWA’s required boot/auth and browser state SHALL persist on its own data volume alongside PostgreSQL message storage. A native deployment SHALL leave that state intact and offline.

#### Scenario: Local source override

- **WHEN** the owner explicitly sets OPENWA_SOURCE to the sibling OpenWa checkout
- **THEN** Compose builds that source without modifying the sibling installation or reusing its runtime volumes

## ADDED Requirements

### Requirement: Exclusive native device lifecycle

A native runtime SHALL use a restricted PostgreSQL device store, require explicit schema initialization and acquire bridge ownership before connecting. It SHALL fence device generations, cancel reconnects on shutdown or ownership loss, and keep diagnostics passive. Switching providers SHALL require an explicit, reviewed transition with no competing writer.

Evidence: `cmd/bifrost/runtime.go`, `docs/RUNTIME.md`, `docs/KUBERNETES.md`.

#### Scenario: Restart during provider downtime

- **WHEN** a verified device is temporarily offline
- **THEN** the runtime remains live but unready, buffers authenticated Telegram input durably and does not dispatch, re-pair or start the gateway
- **AND** a deliberate stop or logout is not treated as permission to reconnect

#### Scenario: Lease lost during reconnect

- **WHEN** the account lease is lost while reconnect or event handling is in flight
- **THEN** stale handlers cannot admit new work, send or mutate receipts and reconnect cannot reopen the old session

#### Scenario: Attempted cutover with incomplete evidence

- **WHEN** a provider change lacks a verified paired checkpoint, compatible frozen work, capability evidence or proof the previous writer stopped
- **THEN** activation is refused and the retained account and provider stores remain recoverable

### Requirement: Verified primary pairing and failed-link retirement

An operator pairing the retained primary account SHALL establish a fresh authenticated encrypted inbox before claiming success. Pairing SHALL NOT dispatch or start the bridge. Only an explicit private-terminal recovery with fresh definitive login rejection and no native work MAY retire a failed checkpoint, preserving both the original evidence and SDK store.

#### Scenario: QR exchange completes but login fails

- **WHEN** the SDK saves keys and the new socket fails authentication or loses ownership during observation
- **THEN** the operator sees no handoff success and neither store is automatically cleared or replaced

#### Scenario: Primary pairing is verified

- **WHEN** a new primary device matches the retained phone and its fresh connection stays authenticated for thirty seconds under both leases
- **THEN** the operator can verify the checkpoint before starting the sole runtime and buffered input remains encrypted without dispatch

#### Scenario: Retire a definitively rejected first link

- **WHEN** the operator confirms the missing link, both stores match, a fresh connection receives login 401 before authentication, and both stores contain no native work
- **THEN** retirement atomically records the account, fingerprint, pairing time and rejection before releasing the active binding, without deleting SDK keys, routing, jobs or receipts
- **AND** pairing cannot adopt the old device and requires a separately prepared empty store

#### Scenario: Ambiguous or unsafe retirement

- **WHEN** login succeeds, the rejection is not a login 401, the checkpoint changes, ownership is lost or retained native work exists
- **THEN** retirement is refused and no replacement is attempted

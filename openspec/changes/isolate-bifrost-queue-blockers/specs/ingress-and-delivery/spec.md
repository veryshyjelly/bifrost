## ADDED Requirements

### Requirement: Passive Telegram membership notifications

Bifrost SHALL complete standalone owner-authorized `my_chat_member` and group join or leave service messages without relay or bot binding changes. Existing observation, account, actor, deduplication and topic checks SHALL remain in force.

#### Scenario: Bot leaves and rejoins

- **WHEN** a Telegram membership update is followed by another update in its stream
- **THEN** the standalone membership event completes without sending and the stream can advance
- **AND** mixed content, commands and other updates are not silently consumed by this rule

### Requirement: Dependency-aware metadata finalization

The worker SHALL leave a metadata finalizer pending without claiming it while any original request or target job is unfinished or a target lacks a terminal outcome. Transactional completion checks SHALL remain authoritative.

#### Scenario: Failed target and unrelated cleanup

- **WHEN** a target fails or becomes uncertain while a seal and independent cleanup are due
- **THEN** cleanup can run without repeatedly attempting the seal or emitting a completion report
- **AND** the original seal becomes eligible once all dependencies resolve without changing original receipts

#### Scenario: Rescheduled target and independent controls

- **WHEN** a metadata target with a later rescheduled deadline competes with due control jobs
- **THEN** independent controls run before that target without bypassing stream ordering or changing chat priority

#### Scenario: Deliberate deferral

- **WHEN** a handler explicitly requeues work under its lease
- **THEN** runtime diagnostics preserve the deferral without logging it as a handler failure

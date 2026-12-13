## ADDED Requirements

### Requirement: Wait for the configured gateway session
The owned `run` lifecycle SHALL wait for the configured OpenWA session with
read-only probes before the ten-minute setup budget begins. It SHALL NOT
start, stop, pair or replace a session. Diagnostic `serve` SHALL remain passive.

#### Scenario: Delayed gateway recovery
- **WHEN** a probe fails transiently or the configured session is in a known non-ready state
- **THEN** the runtime remains unready with authenticated durable ingress but no dispatch or bootstrap mutations
- **AND** it retries with capped backoff respecting provider delays until ready or cancelled
- **AND** a ready result still requires all retained identity and callback checks

#### Scenario: Invalid configuration or lost ownership
- **WHEN** ownership is lost, shutdown begins, a probe is definitively refused or the session response is invalid or mismatched
- **THEN** bootstrap stops without enabling dispatch

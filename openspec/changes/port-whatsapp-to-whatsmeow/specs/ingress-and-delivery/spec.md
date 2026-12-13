## ADDED Requirements

### Requirement: Durable native event boundary

Native WhatsApp events SHALL require the currently owned, verified device and durable, ordered admission before acknowledgement. An inactive provider SHALL NOT admit events. Existing webhook authentication, validation and owner checks SHALL remain intact.

#### Scenario: Commit fails or acknowledgement is lost

- **WHEN** the database fails before admission or the process exits between commit and acknowledgement
- **THEN** the uncommitted event remains recoverable and redelivery of a committed event produces no duplicate work
- **AND** two distinct edits to the same message remain distinct and ordered

#### Scenario: Inactive callback

- **WHEN** an old gateway retries even a correctly signed event after native activation
- **THEN** no native job or additional relay is admitted from that callback

### Requirement: Preserve send evidence across providers

Every provider SHALL respect the existing frozen effect, request and destination. A possible write without a definitive receipt SHALL require review; an SDK reconnect or provider switch SHALL NOT resend it.

Evidence to collect: Capture transport writes and job/effect state on both sides of each crash boundary. Compare `internal/delivery`, `internal/ingress`, `docs/RUNTIME.md` and the active release-pause change.

#### Scenario: Disconnect after a write

- **WHEN** a send reaches the socket but acknowledgement is lost, followed by reconnect and restart
- **THEN** no second mutation is transmitted, the original effect remains uncertain and subsequent work in that stream cannot overtake it
- **AND** history, an echo or a generated message ID cannot independently confirm the send

#### Scenario: Release during a multipart job

- **WHEN** the owner requests a release pause while an effect is in progress
- **THEN** only a job boundary can acknowledge the pause, ingress stays durable and the replacement does not replay completed parts

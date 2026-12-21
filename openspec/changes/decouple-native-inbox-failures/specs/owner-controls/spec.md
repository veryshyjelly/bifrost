## ADDED Requirements

### Requirement: Report native inbox admission independently of dispatch
The native runtime SHALL include a boolean `nativeInboxBlocked` and count `nativeInboxIsolated` in authenticated GET /v1/status and the owner-only /status snapshot. The flag indicates a wait for SDK completion, not an isolated row or connectivity. It SHALL NOT disclose identifiers, message content or raw errors. Runtimes without a native reader SHALL omit both fields.

#### Scenario: Telegram retries after admission resumes
- **WHEN** a status command is prepared while a native packet is retained for review and the Telegram reply is retried later
- **THEN** reuse the frozen flag, count and destination, even if the reader has recovered

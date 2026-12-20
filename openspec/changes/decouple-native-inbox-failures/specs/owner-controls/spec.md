## ADDED Requirements

### Requirement: Report native inbox admission independently of dispatch
The native runtime SHALL include a boolean `nativeInboxBlocked` in authenticated GET /v1/status and the owner-only /status snapshot. The flag describes an ordered local rejection, not connectivity. It SHALL NOT disclose identifiers, message content or raw errors. Runtimes without a native reader SHALL omit the flag.

#### Scenario: Telegram retries after admission resumes
- **WHEN** a status command is prepared while a native packet is retained for review and the Telegram reply is retried later
- **THEN** reuse the frozen flag and destination, even if the reader has recovered

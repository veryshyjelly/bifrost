## MODIFIED Requirements

### Requirement: Retrieval precedence

Historical attachments SHALL reuse retained Telegram media before the selected provider's stored media. Only a documented stored cache miss SHALL trigger bounded source download. OpenWA retrieval SHALL retain the existing fork-specific miss classification.

Evidence to collect: Compare provider traces with `docs/HISTORY-ATTACHMENTS.md` and `docs/STICKER-LIMITS.md`. Verify expired paths, wrong keys, truncated streams, cancellation, retries and protected frozen bytes.

#### Scenario: Source route missing

- **WHEN** the download endpoint returns a route/session error
- **THEN** the bridge treats it as retryable configuration failure rather than declaring the source expired

#### Scenario: Delayed media retry after expiry

- **WHEN** fresh source data arrives asynchronously after a confirmed cache miss
- **THEN** only the matching account, message and media evidence may complete that request, within the declared and streamed byte budgets
- **AND** an offline phone is not evidence of permanent absence and no read or view receipt is sent

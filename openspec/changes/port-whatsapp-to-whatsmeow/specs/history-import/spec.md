## ADDED Requirements

### Requirement: Complete history from asynchronous sources

An asynchronous provider SHALL preserve the existing 1–2000 count range, default 20, deep retrieval above 100, choices, scoped holds, destination receipts and frozen batches. It SHALL establish the complete available batch before posting.

Evidence to collect: Compare `internal/history` and `docs/HISTORY-ATTACHMENTS.md` at 1, 20, 100, 101 and 2000, including legitimate early exhaustion, cancellation and restart.

#### Scenario: Reordered deep pages

- **WHEN** a 2000-message request receives overlapping or out-of-order pages and a restart
- **THEN** only the original account, conversation and request contribute to its batch, parents precede replies and completed packets are not sent twice

#### Scenario: Missing anchor or silent phone

- **WHEN** there is no reliable anchor or a page times out before completeness is established
- **THEN** the bridge does not post or claim a partial batch as complete, releases the affected live hold on failure and preserves the topic

### Requirement: Phone-only native history

Native `/history` SHALL fetch messages from the phone only after an authorized import choice. It SHALL NOT build a local conversation archive or history index, or use previously observed messages, Telegram copies or unsolicited sync pages to supply missing rows. Existing identifiers and receipts MAY be used for anchoring, validation and deduplication, not as substitute message content.

#### Scenario: Phone omits known messages

- **WHEN** the phone responds but the bridge cannot establish a complete batch, even if local delivery data exists
- **THEN** the import fails without posting, releases its scoped hold and preserves the topic
- **AND** the bridge does not reconstruct the missing messages or silently substitute an older batch

#### Scenario: Request-scoped staging ends

- **WHEN** the native fetch fails, expires, is cancelled or freezes a verified complete response
- **THEN** the bridge discards temporary page content for that fetch and does not reuse it for future imports
- **AND** existing frozen delivery plans, receipts and unresolved effects remain available under their recovery rules

## ADDED Requirements

### Requirement: Preserve the first admitted chat timestamp

Native chat source replay SHALL retain the first admitted timestamp when only the valid envelope timestamp changes. It SHALL still verify the account, device, session, chat, stanza, author, direction and original content. It SHALL NOT rewrite the original job, mappings or delivery receipts.

#### Scenario: Same stanza delivered with a new time

- **WHEN** a linked device redelivers a previously admitted chat stanza with a different positive timestamp but matching original evidence
- **THEN** startup or live admission acknowledges the duplicate without a second job or send
- **AND** the next message in the same chat proceeds normally

#### Scenario: Chat attachment is redelivered

- **WHEN** an already admitted chat attachment arrives with only a different positive envelope time
- **THEN** the bridge compares the sealed retrieval descriptor using the first posting time, without downloading the attachment again
- **AND** a change to the retrieval details is still a conflict

#### Scenario: Conflicting redelivery

- **WHEN** the original session, author or content does not match or the timestamp is invalid
- **THEN** the timestamp rule does not authorize acknowledgement
- **AND** the original source and its delivery evidence remain unchanged

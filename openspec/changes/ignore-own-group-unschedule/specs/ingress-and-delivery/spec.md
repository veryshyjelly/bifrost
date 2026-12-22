## ADDED Requirements

### Requirement: Ignore own group schedule cancellation
The bridge SHALL ignore a verified own non-peer group MESSAGE_UNSCHEDULE control carrying an edit attribute and a nonempty target key, without revoking any message or admitting a relay job. This applies only to an unwrapped packet containing only that control and key.

#### Scenario: Schedule cancellation precedes a normal group message
- **WHEN** the bound account cancels a scheduled group message with a standalone control
- **THEN** retire the control and continue normal intake without changing existing copies

#### Scenario: Mixed or inconsistent cancellation
- **WHEN** additional content is present or the claimed own sender is foreign
- **THEN** the exception cannot authorize discard

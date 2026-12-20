## ADDED Requirements

### Requirement: Ignore passive Status protocol mutations
The reader SHALL acknowledge only the inbox marker for a verified standalone Status edit or revoke, without mutating the archive or sending a message.

#### Scenario: Status edit before chat traffic
- **WHEN** a verified Status sender issues an isolated edit or revoke with a matching action attribute
- **THEN** discard that action and continue admission without affecting ordinary chat edits
- **AND** peer, mixed protocol, identity and storage failures remain blocking

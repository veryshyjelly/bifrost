## ADDED Requirements

### Requirement: Ignore unsupported native chat content without holding later messages
The native reader SHALL replace conversation and Status holds with a marker-only transaction for authenticated, unambiguous, pre-storage unsupported content, including multicast application messages. It SHALL retain the duplicate marker but neither the sealed payload nor a delivery job. Offline inspection SHALL classify without committing.

#### Scenario: Startup and live chat progress
- **WHEN** a multicast group video, private attachment, unsupported template, known encrypted application event or locally invalid chat item precedes a supported message
- **THEN** ignore the unsupported item without downloading or sending it and process the next message even for the same chat, alternate identity or Status author
- **AND** replay previously held entries under the same rules

#### Scenario: Invalid evidence or failed admission
- **WHEN** identity conflicts, content is ambiguous, SDK control handling is incomplete, ownership is lost or storage fails
- **THEN** do not treat the failure as an ignored chat item or discard the encrypted row

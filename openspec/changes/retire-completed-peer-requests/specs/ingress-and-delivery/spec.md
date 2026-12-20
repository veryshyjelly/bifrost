## ADDED Requirements

### Requirement: Retire standalone completed self-peer app-state requests
The native inbox SHALL retire only an authenticated standalone self-peer app-state key request with nonempty identifiers and a completed SDK marker. The bridge SHALL NOT answer requests or create a relay job. Key shares and history processing remain independent.

#### Scenario: Completed peer request precedes chat content
- **WHEN** the SDK has completed a matching peer request from the bound account
- **THEN** inspection reports completion and handoff retires the request before processing the next packet

#### Scenario: Unverified or mixed request
- **WHEN** the marker is pending or missing, the sender or chat is foreign, or other content is present
- **THEN** this exception cannot clear the packet

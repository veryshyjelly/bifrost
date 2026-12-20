## ADDED Requirements

### Requirement: Recognize completed setup independently of application edit attributes
After verifying a cleared SDK marker, the bridge SHALL recognize a non-peer version 2 setup-only child with a stanza ID when the SDK accepts the entire message as standalone with only the envelope edit attribute omitted. Inspection and handoff SHALL agree without modifying the saved envelope, replaying setup or emitting a job.

#### Scenario: Completed metadata-only child precedes a chat packet
- **WHEN** the SDK has completed such a setup and the child has an edit attribute
- **THEN** retire only the setup marker and continue ordered admission

#### Scenario: Pending setup or mixed payload
- **WHEN** SDK completion is absent or additional content prevents standalone recognition
- **THEN** do not apply the completed setup exception or relax interrupted recovery checks

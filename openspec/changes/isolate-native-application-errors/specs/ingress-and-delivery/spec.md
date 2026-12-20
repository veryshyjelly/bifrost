## ADDED Requirements

### Requirement: Isolate local application parser failures across message roles
The reader SHALL consume a verified, single application payload or mutation rejected as invalid or unsupported by a local parser, without admission or dispatch. Application edit flags SHALL NOT prevent validation of the sender on a discard-only copy. The filter SHALL NOT consume failed SDK operations, identity conflicts, mixed content, peer controls, unverified encrypted events or storage failures.

#### Scenario: Unsupported group action during startup or live delivery
- **WHEN** a group reaction with an unsupported edit attribute precedes an ordinary message
- **THEN** retire only the reaction payload, keep its deduplication marker and process the next message even in the same conversation
- **AND** supported reactions and removals retain normal target checks and admission

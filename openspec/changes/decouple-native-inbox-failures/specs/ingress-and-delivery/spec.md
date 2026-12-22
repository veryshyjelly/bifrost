## ADDED Requirements

### Requirement: Separate native input rejection from runtime failure
A deterministic local invalid or unsupported classification without permission to discard SHALL preserve the encrypted row and allow later native admissions after verified SDK completion, but SHALL NOT cancel an otherwise verified dispatch runtime. Only authenticated single-application rejections may be discarded as previously specified.

#### Scenario: Unrecognized head at startup or during dispatch
- **WHEN** an authenticated but ambiguous payload fails local classification
- **THEN** retain the head without admitting or acknowledging it, continue same-chat and unrelated traffic, and report the isolated count to authenticated operators
- **AND** a burst of wake notifications cannot force repeated handling of the blocked row
- **AND** a replacement generation rechecks retained rows in order without repeating completed successors

### Requirement: Preserve execution and evidence failures
Identity conflicts, failed evidence, lease loss, SDK operations and persistence failures SHALL NOT receive a discard or local barrier disposition. No provider operation may run in inspection.

#### Scenario: SDK marker expiration and interrupted processing
- **WHEN** a local rejection has no previous isolation receipt
- **THEN** require a completed SDK marker before passing the row, preserving the envelope, payload, sequence and binding in the encrypted journal
- **AND** a verified isolation receipt survives normal marker expiry but never overrides contradictory SDK evidence

#### Scenario: Incomplete vote envelope
- **WHEN** an authenticated vote lacks required envelope data before any SDK call
- **THEN** isolate it after verified SDK completion without cancelling dispatch or treating it as an empty vote

#### Scenario: Failed execution has the same error as rejected input
- **WHEN** storage or an SDK operation returns an invalid or unsupported error
- **THEN** treat that error as execution failure, never as discardable input or a local classification barrier

### Requirement: Confirm absence before ignoring updates to missing messages
The native reader SHALL ignore an edit, revoke or vote only when an account and conversation scoped lookup confirms no target or retained evidence. It SHALL NOT create a target key from the mutation or consume query failures, conflicting evidence or incomplete known targets.

#### Scenario: Update predates device history
- **WHEN** a valid update refers to a source unavailable to the bridge
- **THEN** complete the inbox marker with no new job or target binding and process subsequent messages normally

### Requirement: Verify completed self-device sync without reconstructing it
A context-bearing or companion self-peer app-state share SHALL require SDK completion and exact stored evidence for every entry. The bridge SHALL NOT insert or replace SDK rows for these packets. Interrupted recovery remains limited to the original context-free primary-device envelope.

#### Scenario: Verified companion sync
- **WHEN** the completed standalone share matches the bound account and all persisted SDK evidence
- **THEN** complete the inbox marker without admitting chat content or modifying SDK keys

#### Scenario: Unconfirmed companion sync
- **WHEN** any SDK entry is missing or inconsistent
- **THEN** never treat the share as an isolated parser rejection or acknowledge it

### Requirement: Drain the owned reader before normal worker shutdown
The native runtime SHALL stop the reader between handoffs on normal worker completion without cancelling an in-flight query on the owned connection. Explicit cancellation and lost ownership SHALL still interrupt work.

#### Scenario: Worker returns during an inbox scan
- **WHEN** the worker returns normally with a wakeup scan in flight
- **THEN** join the reader before releasing the generation without losing the device lease

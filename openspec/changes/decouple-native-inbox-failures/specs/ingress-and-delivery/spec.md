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

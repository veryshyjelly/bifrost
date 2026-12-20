## ADDED Requirements

### Requirement: Separate native input rejection from runtime failure
A deterministic local invalid or unsupported classification without permission to discard SHALL preserve the encrypted head and block later native admissions, but SHALL NOT cancel an otherwise verified dispatch runtime. Only authenticated single-application rejections may be discarded as previously specified.

#### Scenario: Unrecognized head at startup or during dispatch
- **WHEN** an authenticated but ambiguous payload fails local classification
- **THEN** retain the head without admitting or acknowledging it, keep independent work available, and expose the block to authenticated operators
- **AND** a burst of wake notifications cannot force repeated handling of the blocked row
- **AND** a replacement generation retries the original row before any successor

### Requirement: Preserve execution and evidence failures
Identity conflicts, failed evidence, lease loss, SDK operations and persistence failures SHALL NOT receive a discard or local barrier disposition. No provider operation may run in inspection.

#### Scenario: Incomplete vote envelope
- **WHEN** an authenticated vote lacks required envelope data before any SDK call
- **THEN** retain it as a local barrier without cancelling dispatch or treating it as an empty vote

#### Scenario: Failed execution has the same error as rejected input
- **WHEN** storage or an SDK operation returns an invalid or unsupported error
- **THEN** treat that error as execution failure, never as discardable input or a local classification barrier

### Requirement: Confirm absence before ignoring updates to missing messages
The native reader SHALL ignore an edit, revoke or vote only when an account and conversation scoped lookup confirms no target or retained evidence. It SHALL NOT create a target key from the mutation or consume query failures, conflicting evidence or incomplete known targets.

#### Scenario: Update predates device history
- **WHEN** a valid update refers to a source unavailable to the bridge
- **THEN** complete the inbox marker with no new job or target binding and process subsequent messages normally

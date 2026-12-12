## ADDED Requirements

### Requirement: Bounded release pause
The ready dispatch runtime SHALL only acknowledge an authenticated loopback
release pause at a single-worker claim boundary, without interrupting a job.

#### Scenario: Replace the bridge image
- **WHEN** an authenticated local operator requests a pause and the worker reaches its next claim
- **THEN** it accepts no new claims for 90 seconds while signed ingress remains durable and ownership monitoring continues
- **AND** the next process starts normally without inheriting a pause or replaying completed work

#### Scenario: Release is abandoned
- **WHEN** the current process still owns the account after the pause expires
- **THEN** it resumes ordinary paced claims automatically

#### Scenario: Unavailable or unauthorized
- **WHEN** a request comes from outside loopback, lacks admin authentication, reaches diagnostic or unready runtime, or cannot reach a claim boundary within five seconds
- **THEN** no pause is acknowledged and no pending request can later pause the worker

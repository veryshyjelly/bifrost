## ADDED Requirements

### Requirement: Retire stale informational notice jobs without replay

The owned `run` worker SHALL periodically skip only independent, unleased jobs
that have been uncertain for at least 168 hours and have a single matching
uncertain informational text packet. Eligible jobs SHALL be limited to
`delivery_problem` and `session_status` management notices and reports of
completed metadata runs. Skipping SHALL retain the original uncertain effect,
plan, deduplication key and source work without claiming successful delivery.

#### Scenario: Old informational send
- **WHEN** the frozen single text packet of an eligible notice has been uncertain for seven days
- **THEN** maintenance closes its job without sending, changing the effect or completing the plan
- **AND** subsequent sweeps and duplicate admission do not repeat the notice

#### Scenario: Unrelated or incomplete evidence
- **WHEN** a send concerns a relay, account operation, command, interactive control, partial delivery or unverified report, or has another unfinished job in its stream
- **THEN** automatic retirement leaves that work under manual review

#### Scenario: Recent uncertainty or concurrent operator review
- **WHEN** a job was recently recovered as uncertain, is locked for review, or has already been retried
- **THEN** the sweep does not override that state even if the original job is old

#### Scenario: Passive diagnostics
- **WHEN** only diagnostic `serve` is running
- **THEN** no retirement runs

## MODIFIED Requirements

### Requirement: Status content

Text, image, video and voice posts SHALL show linked author and native posting time; authenticated local retrieval SHALL preserve captions when media is missing. A native provider SHALL use verified message evidence rather than an advertised external URL.

#### Scenario: Untrusted media URL

- **WHEN** a Status advertises an external media URL
- **THEN** the bridge uses its authenticated local Status endpoint

## ADDED Requirements

### Requirement: Status refresh across disconnection

A provider SHALL preserve startup and `/statuses` refresh for available posts. A partial cache SHALL NOT be treated as proof of a complete refresh.

Evidence to collect: Compare a controlled offline interval against `docs/STATUS-ARCHIVE.md` including duplicates, expiry and mute/unmute. Missing recovery blocks activation.

#### Scenario: Post made during a disconnect

- **WHEN** an unmuted contact posts while the bridge is offline and the post is still available at reconnect
- **THEN** refresh reconciles it once with live events in the shared topic, without a read or view receipt
- **AND** a cleared or muted post is not backfilled

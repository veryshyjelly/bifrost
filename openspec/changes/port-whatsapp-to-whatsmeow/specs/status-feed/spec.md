## MODIFIED Requirements

### Requirement: Status content

Text, image, video and voice posts SHALL show linked author and native posting time; authenticated local retrieval SHALL preserve captions when media is missing. A native provider SHALL use verified message evidence rather than an advertised external URL.

#### Scenario: Untrusted media URL

- **WHEN** a Status advertises an external media URL
- **THEN** the bridge uses its authenticated local Status endpoint

### Requirement: Shared Status archive

The bridge SHALL archive eligible posts in one WhatsApp Status topic, deduplicating live and recovered posts without creating conversations. OpenWA SHALL retain startup and `/statuses` refresh of available posts. With whatsmeow, startup and reconnect SHALL process authenticated posts supplied by WhatsApp, including bootstrap pages, without requiring a complete listing. Posts not supplied during or after downtime MAY be missed. The bridge SHALL NOT add a local Status cache to reconstruct them.

#### Scenario: Source expires

- **WHEN** an already archived Status expires on WhatsApp
- **THEN** its Telegram copy remains

#### Scenario: Post supplied after disconnection

- **WHEN** WhatsApp supplies an eligible unexpired post on reconnect and the same post arrives live
- **THEN** it is archived once without a read or view receipt
- **AND** muted, cleared or previously skipped posts are not backfilled

#### Scenario: Native listing unavailable

- **WHEN** whatsmeow cannot list all available posts at startup or reconnect
- **THEN** absence of that capability alone does not block live relay or schedule a failing refresh loop
- **AND** no partial or empty listing is recorded as a successful refresh

#### Scenario: Owner requests a native refresh without listing support

- **WHEN** the authorized owner uses `/statuses` and whatsmeow lacks a complete listing
- **THEN** the bridge keeps the shared topic and existing controls available and explains that missed posts cannot be checked
- **AND** the bridge does not claim a successful refresh, consult OpenWA or send a WhatsApp read or view receipt

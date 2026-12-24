## ADDED Requirements

### Requirement: Native outbound targets without an echo

A confirmed native WhatsApp send SHALL be addressable without a linked-device echo. The bridge SHALL verify the scoped original mapping, selected effect and receipt against the bound self identity and session-derived stanza. It SHALL NOT derive ownership from a peer or serialized identifier, or adopt an uncertain, ambiguous or conflicting target.

#### Scenario: Owner edits a confirmed message before an echo

- **WHEN** the owner edits a mapped Telegram message in its authorized conversation and the native send is confirmed but no echo exists
- **THEN** the native edit references the original self-authored stanza in that chat with a distinct outer ID
- **AND** duplicate Telegram updates and a worker restart do not repeat the edit, send a replacement, or change the original receipt

#### Scenario: Existing native receipt is used after upgrade

- **WHEN** an authorized interaction or reply references a previously confirmed native send with no inbox key
- **THEN** matching original send evidence suffices without re-uploading media, creating another source or changing the original mapping

#### Scenario: Wrong or unconfirmed evidence

- **WHEN** the original effect is not confirmed or contradicts the target, account, chat, sender or native stanza
- **THEN** the bridge does not send the edit or infer ownership from the Telegram request

#### Scenario: Definitive refusal or unsupported edit

- **WHEN** an edit is unsupported or definitively rejected by WhatsApp
- **THEN** the edit ends with an independent temporary notice and later messages can proceed
- **AND** an ambiguous transport outcome instead remains uncertain for review

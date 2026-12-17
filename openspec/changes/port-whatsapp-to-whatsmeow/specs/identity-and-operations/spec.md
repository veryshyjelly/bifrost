## MODIFIED Requirements

### Requirement: Permanent account identity

BIFROST_ACCOUNT_ID SHALL remain independent of WhatsApp transport, device and credentials, adopt retained stored identity, and reject conflicts with existing state. New provider identifiers SHALL resolve to existing records only through verified account-scoped evidence, never LID display digits.

#### Scenario: Session rotates

- **WHEN** OpenWA session and API key change while the same database is retained
- **THEN** receipts, checkpoints, aliases and uncertain sends retain their account identity

#### Scenario: Old mapped message has an ambiguous sender

- **WHEN** a legacy serialized ID cannot be uniquely related to a native chat, participant and message
- **THEN** a mapped mutation is refused for review without retargeting it, rewriting receipts or merging identities

### Requirement: Setup readiness

Setup SHALL require a connected, identity-verified WhatsApp session, migrate Telegram bots before local API calls and install Telegram callbacks. OpenWA SHALL also install gateway callbacks; native setup SHALL instead register its durable event handler.

Evidence: `docs/IDENTITY-MENTIONS.md` and `docs/RUNTIME.md`.

#### Scenario: Disconnected session

- **WHEN** setup sees an incomplete or disconnected session
- **THEN** migration and callback registration do not proceed

#### Scenario: A different phone is linked

- **WHEN** the device identity disagrees with the retained account or cannot be verified
- **THEN** activation fails before dispatch or bot setup and existing credentials and bindings are preserved

## ADDED Requirements

### Requirement: Native contact lookup through verified device mapping

On a direct LID contact miss the native provider SHALL consult only the active device's verified LID-to-phone mapping for a second directory lookup. It SHALL retain the original contact identity and SHALL NOT populate a phone field from the lookup.

#### Scenario: Contact stored only at a mapped address

- **WHEN** the authenticated device maps a missing LID contact to a valid phone address with a directory record
- **THEN** the bridge uses the record's normal name fields under the requested LID without changing the binding

#### Scenario: Missing or stale evidence

- **WHEN** the device mapping is missing or invalid, the alternative record is absent, or the generation expires during lookup
- **THEN** the bridge returns no contact and never infers a phone address from a display value

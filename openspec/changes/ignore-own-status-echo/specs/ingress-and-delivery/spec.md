## ADDED Requirements

### Requirement: Passive Status ignores own application echoes
The reader SHALL ignore authenticated own Status content and reactions without admitting, downloading or sending them. A device-sent wrapper SHALL contain only the exact Status child addressed to Status.

#### Scenario: Linked device reacts to Status
- **WHEN** our linked device echoes a Status reaction under verified self identity
- **THEN** commit only its inbox marker and continue
- **AND** mixed content, peer controls and conflicting senders remain blocked

### Requirement: Discard non-relay application content before admission
The native reader SHALL ignore verified unsupported application content and non-post Status events, including exact SDK-unwrapped children, before creating work. Only supported posts and chat actions may be admitted. Mixed envelopes, unverified identities, unknown wire fields, protocol and persistence failures SHALL NOT be acknowledged by this filter.

#### Scenario: Unsupported wrapped application content
- **WHEN** an authenticated single-child ephemeral template precedes ordinary text
- **THEN** commit only its duplicate marker, discard its payload and admit the text normally

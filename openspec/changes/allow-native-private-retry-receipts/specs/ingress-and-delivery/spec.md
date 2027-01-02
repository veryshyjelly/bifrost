## ADDED Requirements

### Requirement: Private recipient retry receipts

The native worker SHALL allow WhatsMeow to answer a private recipient's retry only for the exact cached packet of a recent, confirmed, unchanged send in the active generation. It SHALL NOT create a second relay send or change delivery evidence.

#### Scenario: A phone cannot display its private message

- **WHEN** WhatsMeow receives a retry for a server-acknowledged private relay packet and the original account, device, session, destination, stanza, effect and mapping are confirmed
- **THEN** only that requesting device can receive the SDK response under the same message ID, with no additional job, upload, delivery record or mapping
- **AND** phone and LID addresses can match only through the paired device's verified mapping, never by numeric resemblance or a receipt's assertion
- **AND** the authorization log records only the retry count, not message data, identifiers or a claim of receipt

#### Scenario: An early or duplicate request

- **WHEN** the retry arrives before the original outcome commits
- **THEN** the callback may wait briefly for confirmation but refuses the request if confirmation remains missing or ambiguous
- **AND** duplicate, decreasing, out-of-budget or mismatched counts or IDs cannot cause another response
- **AND** a packet is eligible for at most ten minutes, with counts 1–4 per requesting device and at most five devices

#### Scenario: A retry is not authorized

- **WHEN** a request involves a group, broadcast, self, mutation, altered packet, edited or revoked message, unverified sender, expired record, paused runtime, lost ownership or different generation
- **THEN** the SDK is denied permission and no relay fallback or recovery job is started
- **AND** diagnostic clients remain passive and no historical packet is reconstructed after reconnect or restart

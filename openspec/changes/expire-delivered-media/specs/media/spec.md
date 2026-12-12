## ADDED Requirements

### Requirement: Expiry of delivered inbound media
The active runtime SHALL periodically reclaim ordinary bridge-owned media after
24 hours of confirmed Telegram delivery, without changing receipts or plans.

#### Scenario: Confirmed copy
- **WHEN** every reference to a hash is a completed inbound non-sticker plan with an old completed job and a mapped Telegram file receipt
- **THEN** the bridge may remove the local regular file between jobs and new history requests can use the existing provider fallback

#### Scenario: Shared or unresolved bytes
- **WHEN** a hash is also used by an incomplete, failed, uncertain, outbound, sticker or recently delivered plan, or lacks delivery evidence
- **THEN** the file remains available and cleanup never modifies provider state or retained evidence

#### Scenario: Telegram destination is no longer valid
- **WHEN** the matching observation is cleared or in a different thread, or the topic is reserved for retirement
- **THEN** the receipt does not authorize local deletion even if its mapping remains

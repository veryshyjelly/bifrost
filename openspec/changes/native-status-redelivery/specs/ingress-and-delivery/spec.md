## ADDED Requirements

### Requirement: Preserve first admission time for native Status redelivery

A native Status redelivery SHALL match the original job when only its valid envelope time differs. Admission SHALL verify the account, device, session, stream, actor, stanza and all remaining job and media evidence. It SHALL preserve the first posting time, expiry and delivery evidence without creating new work.

#### Scenario: A redelivered post precedes a new message

- **WHEN** the same post arrives in a new envelope with an earlier or later valid timestamp during startup or live operation
- **THEN** admission acknowledges the duplicate and allows the next message through
- **AND** the original job remains the only job for the post

#### Scenario: Expired or already processed Status

- **WHEN** an expired, skipped, cleared or delivered post returns with a fresh envelope time
- **THEN** its original time and disposition are unchanged and the replay does not send or backfill it

#### Scenario: Media redelivery

- **WHEN** a native Status attachment is redelivered with a different valid posting time
- **THEN** the sealed retrieval evidence must match at the original posting time without replacing or downloading the attachment

#### Scenario: Evidence differs

- **WHEN** a timestamp is invalid or the session, caption, attribution, media or other saved evidence differs beyond the posting time
- **THEN** the timestamp rule does not authorize acknowledgement or any rewrite of the original evidence

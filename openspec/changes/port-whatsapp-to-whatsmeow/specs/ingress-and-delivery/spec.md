## ADDED Requirements

### Requirement: Durable native event boundary

Native WhatsApp events SHALL require the currently owned, verified device and durable, ordered admission before acknowledgement. An inactive provider SHALL NOT admit events. Existing webhook authentication, validation and owner checks SHALL remain intact.

#### Scenario: Commit fails or acknowledgement is lost

- **WHEN** the database fails before admission or the process exits between commit and acknowledgement
- **THEN** the uncommitted event remains recoverable and redelivery of a committed event produces no duplicate work
- **AND** two distinct edits to the same message remain distinct and ordered

#### Scenario: Inactive callback

- **WHEN** an old gateway retries even a correctly signed event after native activation
- **THEN** no native job or additional relay is admitted from that callback

### Requirement: Preserve send evidence across providers

Every provider SHALL respect the existing frozen effect, request and destination. A possible write without a definitive receipt SHALL require review; an SDK reconnect or provider switch SHALL NOT resend it.

Evidence to collect: Capture transport writes and job/effect state on both sides of each crash boundary. Compare `internal/delivery`, `internal/ingress`, `docs/RUNTIME.md` and the active release-pause change.

#### Scenario: Disconnect after a write

- **WHEN** a send reaches the socket but acknowledgement is lost, followed by reconnect and restart
- **THEN** no second mutation is transmitted, the original effect remains uncertain and subsequent work in that stream cannot overtake it
- **AND** history, an echo or a generated message ID cannot independently confirm the send

#### Scenario: Release during a multipart job

- **WHEN** the owner requests a release pause while an effect is in progress
- **THEN** only a job boundary can acknowledge the pause, ingress stays durable and the replacement does not replay completed parts

### Requirement: Exact replay of primary sync keys with explicit zero time

For an authenticated primary app-state key share the bridge SHALL accept an explicitly zero timestamp only as confirmation of a pre-existing SDK row for the same device and key ID with identical bytes, fingerprint and zero time. It SHALL NOT create or replace a key based on zero time.

#### Scenario: Older keys already persisted by the SDK

- **WHEN** an otherwise valid share includes explicitly zero timestamps that exactly match existing SDK records
- **THEN** the key share can complete through the transactional inbox without chat admission or changes to those keys

#### Scenario: Missing or conflicting evidence

- **WHEN** a timestamp is absent or negative, or a zero-time key lacks an exact SDK match
- **THEN** the entire handoff fails, preserving its encrypted envelope and rolling back any partial inserts

### Requirement: SDK-owned protocol completion before native handoff

The bridge SHALL preserve the encrypted crash journal but wait for whatsmeow's post-dispatch buffer completion before handing off live children. Whatsmeow SHALL own sender-key processing; the bridge SHALL NOT implement Signal or update live app-state keys. Retained positive-time app-state recovery and exact zero-time checks remain unchanged.

#### Scenario: Setup and message children arrive together

- **WHEN** a standalone pairwise sender-key distribution bound to the authenticated group or Status broadcast precedes application content
- **THEN** neither a periodic scan nor a wake can pass an unfinished SDK child, the setup child creates no bridge job and application content retains normal ordered admission

#### Scenario: Interrupted SDK setup

- **WHEN** a retained standalone distribution has an unfinished SDK marker before connecting
- **THEN** under both ownership leases the offline SDK processes it only into an absent sender session, committing its write and SDK completion together before normal inbox handoff
- **AND** conflicting, ambiguous or failed recovery stays encrypted without replacing a sender session

#### Scenario: Group text accompanies setup in the same child

- **WHEN** an authenticated pairwise group distribution also contains exactly one plain or extended text message and its message secret
- **THEN** after SDK completion the bridge admits that text including mentions in normal order, retaining it on admission failure
- **AND** offline completion requires WhatsMeow to match the existing sender session exactly and verify the message secret in the marker transaction without replacing any existing key

#### Scenario: Completed setup also carries a reaction or another application payload

- **WHEN** the SDK has completed a pairwise distribution bound to the group or Status broadcast and the same child has one application payload (including an SDK-recognized media wrapper)
- **THEN** the bridge removes only the distribution from an admission copy, preserving context and normal routing, privacy checks, conversation holds and retries
- **AND** ambiguous payloads and mixed protocol controls remain blocked; this does not authorize any additional offline recovery

### Requirement: Reactions without a native target after linking

For a valid reaction addition or removal with no native target row, admission SHALL consult scoped retained evidence without binding an identifier from the reaction. An entirely unknown target SHALL be a no-op, not a barrier to subsequent messages. Conflicting evidence and other update kinds SHALL retain their existing checks.

#### Scenario: Reaction to a message absent from both stores

- **WHEN** a newly linked account receives a reaction without a native key or retained source or copy
- **THEN** handoff can finish without a job, target binding, history fetch or outbound effect and the next message can proceed

#### Scenario: Retained gateway target

- **WHEN** the existing read-only resolver verifies a retained target under the same account, conversation, author and direction
- **THEN** admission uses its original message identifier without creating a native key

### Requirement: Isolate unsupported chat content without retiring it

The native reader SHALL retain unrecognized, authenticated single-content chat messages and subsequent messages in the same conversation encrypted, while permitting independent traffic and worker startup. Only a pre-storage unsupported-content classification SHALL create this hold. It SHALL NOT bypass protocol completion, ownership, authentication, mixed-content, storage or identity failures.

#### Scenario: Business template followed by independent traffic

- **WHEN** an unsupported standalone chat template precedes a follow-up from the same direct chat and traffic from a different chat
- **THEN** the template and follow-up remain sealed, including across sender aliases in the authenticated envelope, while unrelated messages and the worker proceed
- **AND** each new scan reconstructs holds in order without acknowledging or discarding held entries

#### Scenario: Malformed supported attachment outside a held conversation

- **WHEN** a single application payload fails local validation before storage but its conversation and source are authenticated
- **THEN** hold that conversation encrypted across scans and restarts while admitting unrelated traffic
- **AND** identity conflicts, ambiguous envelopes, incomplete SDK controls and failed durable writes still stop admission

#### Scenario: SDK message inventory changes

- **WHEN** a pinned SDK adds, renames or removes a top-level message field
- **THEN** compatibility tests require an explicit routing review before release

#### Scenario: Offline inspection

- **WHEN** the owner inspects a stopped paired inbox under exclusive ownership
- **THEN** report only sequence and classification for each retained envelope without dispatch, protocol recovery, acknowledgement or exposing payloads

#### Scenario: Known encrypted application envelope

- **WHEN** a verified non-peer chat contains only an SDK encrypted event edit, message edit, schedule, poll edit or poll option addition with no unknown wire fields
- **THEN** retain the original row and hold that conversation without decrypting, dispatching or acknowledging it while unrelated traffic continues
- **AND** unknown subtypes, mixed content and unverified sources remain blocking failures

#### Scenario: Unsupported media, live location or poll variant

- **WHEN** an authenticated single-content chat contains view-once media, a live location or an unsupported poll mode
- **THEN** retain the encrypted conversation head without sending it or blocking independent chats
- **AND** unambiguous ordinary V5 and V6 text polls use the same validation and option order as earlier versions

#### Scenario: Independent live Status traffic

- **WHEN** a verified Status author sends a standalone unsupported template
- **THEN** hold subsequent live posts from that author and authenticated alternate identity separately from direct chats and other authors
- **AND** protocol messages, ambiguous wrappers and failed writes cannot create these holds

### Requirement: Retry temporary native service failures without retrying delivery

Native connection failures classified by WhatsMeow as internal server error or service unavailable SHALL use the existing bounded reconnect backoff under both leases. The bridge SHALL NOT retry application effects as part of reconnect.

#### Scenario: Temporary outage while connecting

- **WHEN** successive connection attempts return 500 and 503 before an authenticated connection
- **THEN** each client closes before the next is loaded, dispatch waits for authentication, and logout or lease loss remains terminal

### Requirement: Standalone group member-label metadata

A native reader SHALL complete an exact, authenticated, unwrapped `GROUP_MEMBER_LABEL_CHANGE` with a member-label payload as metadata only. The label and badge SHALL NOT establish identity, update the roster, grant privileges or create a relay job. Existing SDK completion and transactional marker rules apply.

#### Scenario: Group label with SDK message context

- **WHEN** an otherwise valid standalone group label includes only a nonempty `messageSecret` in `messageContextInfo`
- **THEN** complete the metadata after SDK processing without interpreting or relaying the secret
- **AND** additional context fields, mixed content and unknown wire fields remain blocked

#### Scenario: Group member changes a label

- **WHEN** a verified group sender supplies only a member-label change and the SDK has finished processing it
- **THEN** the inbox commits its marker without a chat admission and the next eligible message can proceed

#### Scenario: Ambiguous or unverified label

- **WHEN** a label is mixed with another action, wrapped, has unknown fields or lacks verified group provenance
- **THEN** the reader rejects the packet without retiring the encrypted entry

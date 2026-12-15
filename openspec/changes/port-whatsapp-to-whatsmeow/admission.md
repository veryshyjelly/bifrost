# Task 2.3 — durable admission before WhatsApp receipts

**Isolated feasibility checks passed.** `peer_msg` still precedes a bridge callback.
The approved fork lets a PostgreSQL inbox commit a recoverable history
notification before protocol dispatch. The probe recovers the original source
ID and history reference after process death, without provider redelivery.
A separate process can download a synthetic encrypted `RECENT` page and
recover the committed page after expiry. This does not prove live availability,
complete history retrieval or read receipts.
[Direct-message edits](#distinct-edits-and-replay) also survive dispatch and
handoff crashes. These probes do not enable a native provider or pass Gate A.

## Reproduce

Set `BIFROST_TEST_DATABASE_URL` to a disposable PostgreSQL instance, never a
live store. No pairing, credentials from a device or remote traffic are needed.

```sh
make whatsmeow-admission-check
sh scripts/whatsmeow-write-check.sh --admission -run '^Test(Inbound|Inbox)' -timeout=3m -count=10
```

## Without staging (negative control)

The [probe](../../../internal/providers/whatsmeow/testdata/admission/inbound_test.go)
uses separate temporary schemas for the SDK store and the bridge. It injects
fixture plaintext into the SDK's decryption transaction, then runs a buffered
message through `handleEncryptedMessage` and a success-status callback. A
PostgreSQL constraint forces admission rollback. The peer decodes only the
first frame on its synthetic loopback transport. The cases use `SynchronousAck`,
`EnableDecryptedEventBuffer`, `ManualHistorySyncDownload` and
`DisableManualHistorySyncReceipt`, all set to true.

| Case | Observed in 10/10 race-enabled runs, Go 1.27.4 and PostgreSQL 18.6 |
| --- | --- |
| Ordinary DM, rejected admission | Zero jobs, no receipt through socket close, plaintext retained. |
| Redeliver after removing the fault and reopening the client | One job committed, plaintext cleared, inactive delivery receipt. |
| Repeat the processed stanza | Still one job, no second callback, inactive delivery receipt. |
| Own-device history notification | `peer_msg` arrived while the callback was blocked **before** the database call. Releasing the callback caused the intended rollback: zero jobs, plaintext retained, no automatic history download. |

The [SDK protocol handler](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/message.go#L898-L950)
checks the manual flags for download and `hist_sync`, but separately schedules
`peer_msg` for the peer category. [Protocol processing precedes callback dispatch](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/message.go#L1186-L1193).
Returning false from the callback cannot recall a receipt already sent.

## PostgreSQL inbox feasibility

The [inbox probe](../../../internal/providers/whatsmeow/testdata/admission/inbox_test.go)
uses `sqlstore.NewWithWrappedDB` and wraps `store.EventBuffer`. Inside
`PutBufferedEvent` it inserts only a synthetic hash marker using the **same**
`dbutil.Database` and transaction context as the SDK. No second copy of the
payload, new service, SDK patch or production migration is involved.

| Race-enabled control (10/10 each) | Result |
| --- | --- |
| Exit the child after both INSERTs but before decryption commit | Neither row visible from the parent's independent connection. |
| Exit immediately after `bufferedDecrypt` returns successfully | One matching marker and SDK record with retained plaintext. |
| Reopen against one pending history record twice, varying only the outer stanza ID | Both the callback and decoded `peer_msg` receipt used the supplied ID each time. |

The last control uses `category=peer`, `type=text` and rejects each callback.
The counterexample does **not** assume WhatsApp changes IDs on redelivery.
It shows that the stored record does not uniquely determine the original ID.
The [DM hash](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/message.go#L606-L637)
binds ciphertext, mode and encryption sender, not the outer stanza ID.
[PutBufferedEvent](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/store/store.go#L166-L171)
adds plaintext and server time, but no envelope. The dispatch loop passes a
shared event context, not a per-message source identity. Neither log scraping
nor guessing from timestamps is a supported recovery mechanism.

## Original upstream proposal (not submitted)

Can the SDK optionally expose the parsed source envelope to the buffer in
its decryption transaction, before protocol dispatch, without changing default
behavior? For example, supply a typed accessor on the per-message context
for `MessageInfo` and the encrypted child's version, type and position. Keep
it available on buffer hits as well as inserts. A staging failure or failed
commit must stop dispatch and receipts, not fall through to ordinary decryption
retry handling. The related [upstream issue #1364](https://github.com/tulir/whatsmeow/issues/1364)
concerns extra sender receipts, not this transaction boundary.

Before accepting a solution, recover a protected, bounded, account- and
device-scoped envelope after process death **without** supplying the stanza
again. Verify admission order, idempotent handoff to the separate bridge
journal, cleanup only after commit, and refusal with no receipt on storage
failure. Re-run the peer gate against that durable boundary; a hash marker
does not qualify. Do not assume provider redelivery or suppress all receipts.

These original controls do not exercise live Signal key exchange or handler
panic. See the later experiments below for shutdown and download recovery.
The outbound write gate is independent.

## Fork experiment — isolated harness only

The [approved patch](dependencies.md#approved-fork-for-task-23)
adds `EnableEventBufferEnvelope` (off by default). It enables buffering and
passes the current `MessageInfo`, child index, encryption type, version and
retry count to lookup and decryption via `EventBufferEnvelopeFromContext`.
No change to the `store.EventBuffer` interface. Begin and commit errors stop
dispatch in this mode, and the decryption panic path does not ACK. Successful
peer receipts still precede the application callback: the intended durable
boundary is **inside the decryption transaction**, not the callback.

The fork's race tests use generated Signal prekeys and an in-memory store.
A separate local loopback experiment using the existing synthetic transport
observed the expected `peer_msg` on success and no frames through socket close
on lookup, begin, insert or commit failure (10 runs per case). This is not a
PostgreSQL recovery result. The fork does not implement an inbox.

## PostgreSQL history staging and restart

The [staging wrapper](../../../internal/providers/whatsmeow/testdata/admission/stage_test.go)
originally accepted only synthetic v2 own-device peer history notifications. It wraps the
fork's event buffer in the SDK's decryption transaction. Each temporary schema
has one account and device; the test passes a random ephemeral
key to its children, deriving separate encryption and authentication keys
bound to the fixture account, device JID and generation. The test writer epoch
is separate from this persistent device scope. This is not live ownership or key management.

- The SDK buffer stores a keyed marker, not plaintext. The inbox stores a
  single AES-GCM encrypted envelope and padded protobuf (1 MiB sealed limit).
  A keyed binding covers the ciphertext hash and parsed envelope. A cache hit
  must match that binding, not infer an ID from ciphertext. Treat conflicting
  metadata as a refusal, not a replacement for the original.
- A fresh process locks the oldest pending row, authenticates it, validates
  the notification and calls the real `Store.Admit` with a sealed **probe** job
  in the independent bridge schema. A duplicate must match the exact existing
  account, dedup, stream, kind and payload. No distributed transaction.
- Clear the marker and staged ciphertext together only after journal commit or
  verified duplicate. A keyed tombstone remains in the disposable schema;
  production retention, aggregate quotas and secure key provisioning remain open.

The [crash and transport tests](../../../internal/providers/whatsmeow/testdata/admission/recovery_test.go)
use generated Signal prekeys, PostgreSQL 18.6 and loopback sockets. All cases
passed ten race-enabled runs on Go 1.27.4. Child exits
skip cleanup, and recovery receives no stanza or sender input.

| Fault or control | Required result |
| --- | --- |
| Exit inside decryption before commit | No marker or pending ciphertext. No assumption that a provider will retry. |
| Immediate insert failure or deferred commit rejection | No callback, receipt or ACK through normal socket close; both writes roll back. |
| Exit after staging before protocol dispatch, or after decoding `peer_msg` inside the callback | Original ID, timestamp, sender, history path, key and chunk survive. |
| Stale generation or journal rejection | No handoff; retain the pending packet. |
| Exit after independent journal commit before cleanup | Replay compares the exact existing packet, leaves one pending job and removes staging bytes. |
| Missing, corrupted or contradictory evidence on redelivery | No callback or frame. Matching redelivery reuses the one pending packet. |
| Two pending messages or conflicting job | Preserve admission order. Never retire an unrelated job or skip its blocked head. |

The original early-receipt test now explicitly requires that unsafe behavior
**without** the inbox as a negative control. The positive gate checks storage
failure and post-receipt restart separately. No live credentials, production
migrations or real jobs.

## Competing writers, shutdown and lost commit replies

The [race probes](../../../internal/providers/whatsmeow/testdata/admission/fences_test.go)
use a singleton writer row per disposable device schema. Locking only the
oldest visible inbox row is insufficient: sequence allocation does not imply
commit order. `SELECT ... FOR UPDATE` on the writer row serializes decryption
before sequence allocation and checks the active epoch inside the transaction.
Lookup, SDK cleanup and handoff also check and lock that row. Cache misses
recheck ownership during decryption. A new process epoch does not rotate the
persistent device identity or encryption scope.

| Controlled interleaving | Required result |
| --- | --- |
| Hold the first encrypted insert before commit. Start a second handler with an older server timestamp. | PostgreSQL reports a blocked backend via `pg_blocking_pids`. Neither row is visible until release. Both notifications reach the journal in admission order, not timestamp order. |
| Retire after a cache miss but before the decryption transaction. | The old handle never enters decryption or sends a receipt. The successor decrypts and stages the same ciphertext. |
| Pause the callback after the peer receipt, retire the writer and disconnect, then return success. | Old cleanup cannot erase the marker. Neither a repeated nor a fresh stanza dispatches on the retired handle. Only the next epoch can hand off the pending record. |
| Inject an error after a real decryption commit. | The SDK sends no frame and dispatches no callback. A fresh client can recover the committed work. |
| Inject an error after journal commit but before device cleanup. | The staged copy remains. Retrying verifies the original job and leaves one job, not two. |

These are API-boundary fault injections, not a physical network outage. The
fixture uses synthetic sockets and independent connections, not two logged-in
providers. The lock orders transactions once acquired; it does not reconstruct
network ordering before acquisition. It also spans the separate journal call
in the probe, so a production rollout needs bounded waits and ownership review.

## Independent download and page commit

The SDK [automatic loop](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/message.go#L768-L779)
attempts remote deletion after dispatch without checking callback success.
`DownloadHistorySync` also decompresses without a byte ceiling and can write
device state with failures logged rather than returned. The
[page probe](../../../internal/providers/whatsmeow/testdata/admission/page_test.go)
keeps the manual flags above, calls `Client.Download` for media authentication
and decryption, then separately bounds zlib output and parses the protobuf.
It does **not** delete media, send `hist_sync` or claim to have applied SDK
side effects such as contact mappings or message secrets.

The [fixture](../../../internal/providers/whatsmeow/testdata/admission/download_test.go)
wraps a synthetic two-message `RECENT` page in history media encryption. The
Signal notification goes through the normal probe inbox and encrypted handoff.
After inbox cleanup, child processes receive no stanza, page or media key as
input. They claim the journal job, open its authenticated notification and use
a loopback-only media transport. An independent bridge transaction saves one
AES-GCM sealed compressed page bound to the job and source binding. The
writer epoch and live job claim are checked before lookup and again at commit;
neither lock spans HTTP. Reopening verifies the page against the notification
before the test completes the job.

| Fault | Observed outcome |
| --- | --- |
| Process exits after page INSERT, before commit | Zero pages. Recovering the expired job lease permits a second GET using the original notification. |
| Second process exits after commit, before job completion | One page. With the media endpoint now expired, a fresh claim recovers both original messages in order, no third GET. |
| HTTP 410 before page commit or corrupt encrypted media | No page or success. The notification remains available, not evidence of exhausted history. |
| Excess wire bytes or expanded data, wrong chunk or mismatched message/chat | No page. Both compressed and expanded data are capped at 1 MiB for this fixture, allowing encryption overhead on the wire. |
| Job lease expires or device writer retires during GET | New ownership is observed before publication; no page. |
| Committed page altered | Authentication fails; neither replacement nor another GET. |

Returning a size error directly from `RoundTrip` caused **five** GETs: Go
wrapped it in `url.Error`, classified by the SDK as a retryable network error.
Bounding the response body instead stopped this single-host fixture after one
GET. This does not establish a production retry policy across multiple hosts.

This is one page, not chat indexing, live expiry recovery, a retention
policy, or task 2.4 on-demand pagination. A lost file before page commit still
requires separate recovery; no provider redelivery or re-upload was simulated.

## Distinct edits and replay

The [edit probe](../../../internal/providers/whatsmeow/testdata/admission/edit_test.go)
uses the same encrypted inbox, PostgreSQL journal and writer fence. It covers
synthetic v2 incoming text edits from remote LID direct chats. The SDK's
[BuildEdit](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/send.go#L616-L633)
puts the original message key inside the encrypted wrapper. In this fixture the
sender authored the original, and its remote JID is the receiving account.
Neither a LID display number nor the edited text identifies the sender.

The dedup key hashes account, direction/kind, chat, sender and **outer edit
ID**. The authenticated packet retains the original target, timestamps, sender
and changed content. Neither a writer epoch nor the ciphertext enters the key.
A duplicate journal key is insufficient for cleanup: reopen the original sealed
job in its stream, verify its identity and compare complete unpadded protobufs.
Different random padding, Signal ciphertext and storage nonces alone do not
make new work. The original history handoff still requires exact packet equality.

| Controlled input | Required result |
| --- | --- |
| Same original, server second and edit millisecond; IDs `edit-z` then `edit-a` | Both edits survive in admission order. The second cannot be claimed while the first runs. |
| Replay the first ciphertext, then encrypt the same edit again | Exact replay has no second callback. Fresh encryption stages separately but reconciles to the original job. |
| Exit after decoding the inactive delivery receipts, then exit after the first job commit | Three staged packets survive SDK marker cleanup. A new writer drains them without redelivery, leaving exactly two jobs with the original target and content. |
| Same ID and content from another chat | Separate dedup keys and streams. |
| Reuse an ID in the same chat with conflicting content | No second job. Preserve the conflicting encrypted packet for review. |
| Missing target, outer ID equal to target, or missing edit attribute | No dispatch, staging or receipt. |
| PostgreSQL refuses the insert | No receipt. A fresh client decrypts the same ciphertext after the fault is removed. |
| Handler panics | The SDK still sends an inactive delivery receipt and clears its marker. A fresh client recovers the staged edit independently. |

This completes the **isolated** task 2.3 experiments. It does not establish
live mutation IDs, alias equivalence, group or newsletter semantics, key
rotation, old message compatibility, or application of edits to Telegram.
Those require separate evidence; the probe rejects unsupported shapes rather
than synthesizing an ID from text or time. The `inactive` receipt is not a read
receipt. No production configuration, migration or live account is involved.

### Worker boundary (isolated text)

`TestNativeTextThroughWorker` starts with an SDK event, not an encrypted
packet. It checks the bound device on the owning PostgreSQL connection,
commits source/key/job together and exercises the explicit native text
dispatch option against fixture providers. Peer quotes cannot reserve IDs.
The `wm:` namespace is not accepted via ordinary `Admit`. Existing OpenWA
`ow:` jobs keep their decoder. The production dispatcher does not opt in.
This is **not** a live inbox: wiring the durable pre-ACK buffer and recovery,
including handling unsupported payloads and session changes, is still required.

The same fixture now returns an owner reply via a simulated native transport,
records its confirmed receipt and suppresses the matching later echo. The
separate read job groups confirmed incoming native IDs by sender. Migration
48 tracks successful receipt writes; it does not prove remote observation.
`TestUncertainRetiresSender` checks lost/malformed replies, explicit refusal
and cancelled generations. This does not yet cover echoes before mapping,
quotes without source evidence, disconnected recovery or live SDK writes.

### Encrypted native inbox (isolated)

`WithInbox` checks the prepared identity and pinned device under both locks.
The fork's decryption transaction and inbox use a single shared dbutil handle.
A marker in the SDK buffer authenticates the envelope and ciphertext hash;
the restricted store holds a random-nonce AES-GCM packet with keys derived
from the bridge key, device fingerprint and account. A successful handoff
clears ciphertext, leaving only the authenticated deduplication marker. A
malformed or unsupported packet must not be acknowledged by the handoff
callback. There is no pending packet TTL. `testInbox` within the isolated
device suite uses a synthetic v2 envelope, exercises rollback and SDK marker
clearing, then interrupts after bridge commit and verifies one job on reopen.
This fixture injects the envelope at the staging boundary; it does not prove
live decryption, automatic replay, group key distribution or reconnect wiring.

### Incoming adapter and inbox handoff (isolated, partial)

`Receiver.Admit` can run inside `Inbox.Handoff` under a verified generation.
`NativeText`, `NativeStructured` and `NativeUpdates` are separate, disabled
by default dispatcher permissions. Ordinary ingress cannot enqueue `wm:`
jobs. Native changes require original account/chat/stanza and author evidence;
the outer ID identifies the update, not the affected message. Replaying an
update compares the stored stream and JSON payload. Known native sources
compare the original relay projection; unmapped quotes do not acquire new
bindings on replay. This is not raw protobuf equivalence.

Run `go test -race ./internal/providers/whatsmeow/... ./internal/postgres`
with `BIFROST_TEST_PG_BIN` pointing to a directory containing `initdb` and
`pg_ctl`, and `BIFROST_TEST_DATABASE_URL` pointing only to a disposable
PostgreSQL instance. The restricted-store test creates its own cluster.

- `TestNativeStructuredThroughWorker` covers locations, contacts, poll choices,
  duplicate admission and conflicting replay. Poll secrets are not job fields.
- `TestNativeUpdatesThroughWorker` covers two edits, sender revocation,
  conflicting replay and wrong author. `TestNativeReactionRemovalThroughWorker`
  verifies a reaction clear is not a revoke and keeps the mapped bot.
- `TestIncomingNativeVoteThroughWorker` uses synthetic SDK secrets, checks
  authenticated decryption, rejects tampering and unknown hashes and preserves
  original option text in the attributed notice. Only polls with a native
  source job are resolved. This does not persist or recover missing secrets.
- `TestPassiveNativeTextStatus` checks original posting time, expiry and no
  read target. This is not a full refresh or a Status media implementation.
- `TestIsolatedDeviceStore/session` adds a structured handoff and two attempts
  on the same unsupported encrypted head. The input is synthetic, not a live
  protocol session. Unsupported heads deliberately block later transfers.

No active run composition. Incoming attachments need bounded authenticated
retrieval at the worker boundary, not plaintext or media credentials in the
job. Pre-plan downloads cannot rely on the existing plan-only cleanup query
for protection. Also open: admin revokes, caption edits, unbound/late targets,
legacy and outbound poll sources, group key distribution, live session events,
passive media Status refresh and on-demand history. Do not enable a provider
or clear blocked ciphertext on the basis of these tests.

### Incoming attachments (isolated, partial; supersedes the retrieval gap above)

`Receiver` now handles images, videos, documents, audio, voice and stickers,
plus passive image/video/voice Status posts. Mixed, malformed and view-once
packets still block handoff. Migration 49 adds encrypted download descriptors,
not an archive of media bytes. Each descriptor is authenticated for the device,
account, session, source chat and message. It commits with the job. Replays
check the descriptor as well as the public projection; no changed path or
key is adopted. Descriptors currently persist, including after Status expiry.

Construct `NewMediaSource` before connecting the generation's SDK client. The
worker checks frozen assets and Telegram first. Native retrieval uses only the
SDK's media host and direct path, disallows redirects, bounds encrypted reads
and verifies the decrypted length and SHA-256. The SDK still buffers in memory.
Status retrieval rejects expired posts and does not mark them viewed. The
existing plan and asset cleanup policy is unchanged. Missing descriptors and
CDN 404/410 currently produce missing-media notices; no phone re-upload or
path replacement is attempted. Other download failures are retryable.

- `TestIsolatedDeviceStore/session` checks encrypted chat handoff, duplicates,
  Status isolation and changed-key refusal. `TestNativePhotoThroughWorker`
  exercises one synthetic download and checks the upload, caption and mapping.
- `TestIncomingAttachments`, `TestMediaWireBound` and `TestNativeDownload`
  check packet translation, ciphertext limits, corrupt plaintext, session
  scope, missing data, expiry and freezing through the attachment service.

No live CDN, recipient rendering, full Status refresh, media retry protocol,
active runtime or Cantor cutover is claimed by these fixtures.

### Secondary login control evidence

A fresh secondary pairing followed by an authenticated inbox generation
retained one primary-device `COMPANION_CANONICAL_USER_NONCE_FETCH` response.
Offline authenticated decoding confirmed the narrow peer shape. This is
neither a conversation nor a history result. Only the exact unwrapped
single-result response from the primary self peer is terminal without a
bridge job. Its handoff commits the existing authenticated inbox marker;
no nonce or identifier is copied into delivery state. Other operations,
unknown fields and mixed payloads remain blocked. Recognition was checked
offline; this does not establish subsequent live replay or chat delivery.

On the next authenticated secondary connection the nonce row cleared and a
primary-device initial security-notification setting was retained. Its exact
peer shape was verified offline. An explicit true or false value is device
metadata only: no settings change, bridge job or Telegram output. Missing
values, additional fields and non-primary senders remain unsupported.

The next secondary connection cleared the settings packet and retained an
`APP_STATE_SYNC_KEY_SHARE` from the primary phone. Two SDK keys were absent
on inspection. Unlike metadata, this requires durable device-store recovery.
The inbox transaction inserts only missing rows, checks bytes, fingerprints
and timestamps against the pinned SDK layout and commits them with marker
completion. Mixed or conflicting shares roll back. A rollback-only rehearsal
matched the captured share twice. This does not prove app-state patch sync.

On the subsequent authenticated secondary connection, both SDK keys were
present and the first three inbox markers completed. An inline INITIAL_BOOTSTRAP
history notification remained sealed at the head. This is not live chat and
must not be discarded or treated as a complete history import.

For a separately authorized secondary account, `capture-secondary` with
`CAPTURE SECONDARY INBOX` runs the same owned encrypted receiver for at most
90 seconds, without invoking handoff at all. WhatsApp traffic can be acknowledged
and stored locally, including private messages. No job dispatch, pairing, queue
clearing or history request is enabled. The pending head and subsequent rows
remain for ordered processing. `observed` indicates authentication only. This
lab diagnostic does not remove the history activation gate.

### Startup snapshot staging

An authorized secondary capture left six pending envelopes. Offline inspection
identified bootstrap, initial Status, push names, non-blocking data and two
incoming direct texts. The Status fixture sink accepted five videos, including
two with no direct path. Bounded mapping records in a Status page are not
applied as alias evidence. Only a missing path with otherwise valid media
evidence qualifies for the existing unavailable-media caption behavior.

Re-run the explicit `store-inbox` operation offline to add `bifrost_pending_sync`
to the dedicated device schema. It preserves old markers and does not start a
session. Without that extension a handoff requiring it fails closed. For the
three recognized unsolicited non-Status sync types, the device transaction
preserves the original encrypted notification in that table, linked by hash
to the sequence and binding in `bifrost_inbox`. No history is forwarded as
live chat. A staged notification is not an imported page. Referenced downloads
can expire; these pending rows need a separate consumer before qualification.
On-demand pages remain gated. The secondary capture was classified offline,
not a successful live replay or evidence of production readiness.

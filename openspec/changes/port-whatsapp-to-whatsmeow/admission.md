# Task 2.3 — durable admission before peer-history receipts

**Partial proof, isolated only.** `peer_msg` still precedes a bridge callback.
The approved fork lets a PostgreSQL inbox commit a recoverable history
notification before protocol dispatch. The probe recovers the original source
ID and history reference after process death, without provider redelivery.
This is not a read receipt, proof of lost history, or a history download test.
Task 2.3 remains open; do not advance to task 2.4 or enable a native provider.

## Reproduce

Set `BIFROST_TEST_DATABASE_URL` to a disposable PostgreSQL instance, never a
live store. No pairing, credentials from a device or remote traffic are needed.

```sh
make whatsmeow-admission-check
sh scripts/whatsmeow-write-check.sh --admission -run '^Test(Inbound|Inbox)' -count=10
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

These synthetic checks do not exercise live Signal key exchange, delayed
delivery, handler panic, shutdown races, or independent history download and
commit recovery. The outbound write gate is independent and still passes.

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
accepts only synthetic v2 own-device peer history notifications. It wraps the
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
Task 2.3 remains open for independent history download/commit recovery and
coverage beyond this single peer-notification type, including distinct edits.

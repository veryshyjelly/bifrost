# Task 2.3 — receipt before peer-history admission

**Blocked on the reviewed revision.** For a synthetic own-device history
notification with `category=peer`, the SDK emitted a `peer_msg` protocol
receipt before the bridge could commit a job. This is not a read receipt or
proof of lost history. It violates the proposed [admission ordering](specs/ingress-and-delivery/spec.md)
unless an earlier durable boundary or a different receipt policy is reviewed.
Do not advance to task 2.4 or activate a native provider on this evidence.

## Reproduce

Set `BIFROST_TEST_DATABASE_URL` to a disposable PostgreSQL instance, never a
live store. No pairing, credentials from a device or remote traffic are needed.

```sh
make whatsmeow-admission-check  # currently nonzero: TestInboundPeerHistoryGate
sh scripts/whatsmeow-write-check.sh --admission -run '^TestInbound' -count=10
sh scripts/whatsmeow-write-check.sh --admission -run '^TestInbox' -count=10
```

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

## Proposed upstream request (not submitted)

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

## Fork experiment — not yet integrated

The [candidate patch](dependencies.md#candidate-fork-for-task-23--pending-owner-approval)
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

Keep task 2.3 blocked until the approved candidate is tested with a real
transactional inbox. Reject missing or inconsistent staging evidence on buffer
hits, rather than treating the current envelope as the original. Test restart
without a supplied stanza, protected staging, commit ambiguity, independent
history work and the original fault controls before changing the gate.

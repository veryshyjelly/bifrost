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

## Decision required

Prefer a reviewed upstream option to defer the peer receipt until successful
admission. Alternatively, review a protected, recoverable pre-dispatch inbox
before storing additional sensitive evidence. Plaintext in the SDK buffer alone
is not a complete source envelope or a committed bridge job. Do not assume
provider redelivery, silently suppress all protocol receipts or patch the pin.

The tests model redelivery explicitly, not actual server retries, Signal key
exchange or complete history processing. Crash points before and after device
and bridge commits, delayed delivery, handler failure/panic and shutdown races,
and independent history download/commit recovery remain unproven. The outbound
write gate is independent and still passes.

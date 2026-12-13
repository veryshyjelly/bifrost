# Task 2.2 — fast reconnect replays a message

**Blocked, 2026-12-13 UTC.** The [reviewed revision](dependencies.md) does not
satisfy the [send evidence requirement](specs/ingress-and-delivery/spec.md)
when a new connection becomes available on the same client before an
interrupted send returns. Do not proceed to 2.3 or wire this into dispatch.

## Reproduce without an account

```sh
make whatsmeow-write-check  # nonzero on this pin: TestNoReplayAfterReconnect
sh scripts/whatsmeow-write-check.sh -run '^TestWriteControls$'
sh scripts/whatsmeow-write-check.sh -run 'TestNoReplayAfterReconnect|TestWriteControls/retire_before_fresh_client' -count=10
```

The [runner](../../../scripts/whatsmeow-write-check.sh) asks Go for the pinned
package's build inputs and compiles a temporary copy with one [package-local
test](../../../internal/providers/whatsmeow/testdata/write_test.go). This lets
the fixture attach a synthetic authenticated socket without changing SDK code,
the module cache, `go.mod` or the runtime. The candidate gate is separate from
`make check`, which must continue to pass for the existing OpenWA bridge.

The test calls `SendMessage` once with a fixed ID. Newsletter encoding avoids
contact discovery and device keys; the response wait and retry branch are shared
with private and group sends. A loopback WebSocket peer observes the actual
binary frames. It drops the first connection after reading the message, before
any ACK. After the SDK emits `Disconnected`, the test attaches a replacement
socket and signals readiness. Both automatic reconnect settings are disabled;
the test controls the timing of the reconnect, not the decision to resend.

## Observed on Go 1.27.4, darwin/arm64, race detector enabled

| Case | Observation |
| --- | --- |
| No socket | `ErrNotConnected` before any transport write. |
| Explicit 403 ACK | One write; `ErrServerReturnedError`. |
| ACK after timeout | One write; `ErrMessageTimedOut`; late ACK matched no waiter. |
| Stream error 503 without reconnect | One write; `DisconnectedError` after the reconnect wait. |
| Fast replacement socket on the **same** client | **10/10**: two writes before any ACK. An ACK injected only after the second write matched and `SendMessage` returned success. |
| Disconnect, join interrupted send, construct **fresh** client | **10/10**: old send returned `DisconnectedError`; fresh client emitted no frame and inherited no waiter for the delayed ACK. |

The first frames on the two sockets were byte-identical with deterministic
synthetic transport keys. Real connections need not produce identical ciphertext.
This demonstrates a second write, **not** two recipient deliveries or a claim
about server deduplication. No real account, messages or provider traffic were used.

[`SendMessage`](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/send.go#L456-L462)
invokes [`retryFrame`](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/request.go#L185-L217),
which can wait five seconds, register another waiter and write the saved payload
again. This happens **inside** a single SDK call, before Bifrost could record
uncertainty. Neither a stable ID nor disabling automatic reconnect alone prevents it.

## Required next review

The fresh-client control is not yet a lifecycle fix. Consider a fence that
prevents reconnect on the retired client, stops and joins all outstanding
calls, preserves possible writes as uncertain, then permits only a new client
generation. Test concurrent shutdown, reconnect races, stale ACKs and a real
process crash with durable effect state. If this cannot be guaranteed, seek a
reviewed upstream no-replay option. Do not use a timed sleep as a fence, silently
patch the dependency or weaken the uncertainty rule.

The existing PostgreSQL controls `TestExpiredSendRequiresReviewAndFencesStaleWorker`,
`TestNewConnectionDoesNotResetLiveEffectAndCrashAfterReceiptDoesNotResend` and
`TestRealWorkerUncertaintyRequiresReviewAndPreservesDiscardedBranches` passed
separately. They do not exercise a native send across process death. That
combined proof remains outstanding.

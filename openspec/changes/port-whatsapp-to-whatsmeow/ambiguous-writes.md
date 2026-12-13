# Task 2.2 — prevent retransmission on reconnect

**Original blocker, 2026-12-13 UTC.** The [reviewed revision](dependencies.md) does not
satisfy the [send evidence requirement](specs/ingress-and-delivery/spec.md)
when a new connection becomes available on the same client before an
interrupted send returns. Same-client reconnect is still prohibited. The owner
approved testing a fresh client per generation, not patching the SDK or changing
the delivery contract.

**Task 2.2 passed for the isolated fresh-client path only.** The same-client
control still reproduces the original blocker. No live pairing, chat send,
production selector or deployment was involved.

## Reproduce without an account

For the full gate set `BIFROST_TEST_DATABASE_URL` to an isolated disposable
PostgreSQL instance. The two filtered commands only exercise socket controls.

```sh
make whatsmeow-write-check
sh scripts/whatsmeow-write-check.sh -run '^TestWriteControls$'
sh scripts/whatsmeow-write-check.sh -run 'TestFenced|TestStopDuring|TestUnsafe' -count=30
```

The [runner](../../../scripts/whatsmeow-write-check.sh) asks Go for the pinned
package's build inputs and compiles a temporary copy with [package-local
tests](../../../internal/providers/whatsmeow/testdata/). This lets
the fixture attach a synthetic authenticated socket without changing SDK code,
the module cache, `go.mod` or the runtime. The candidate gate is separate from
`make check`, which must continue to pass for the existing OpenWA bridge.

The unfenced positive control calls `SendMessage` once with a fixed ID. Newsletter encoding avoids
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

## Isolated sender workaround

The [candidate sender](../../../internal/providers/whatsmeow/testdata/generation_test.go)
is part of the probe only. It constructs each SDK client once, disables automatic
and login reconnects, and refuses peer-requested retries. No production selector
or SDK patch is involved. A supervisor must request replacement **outside** an
SDK event handler; the handler must not wait for its own shutdown.

1. Admit one mutation on the current handle. Reject competing or retired work
   before it can queue inside the SDK. Hold admission across `Effects.Do`, not
   just the transport write.
2. Retire the handle, disconnect to wake SDK waiters, cancel the call and join
   its outcome recording. A possible write without a valid receipt is uncertain.
   A server refusal and a failure before admission are separate outcomes.
3. Only the expected handle can rotate. Open a fresh client for the same device
   after the old action finishes. Do not move request waiters or resubmit the
   interrupted message. Final stop cancels pending opening and prevents restart.

In 30 race-enabled runs, `TestUnsafeSameClientReplayControl` reproduced the
second write every time. The [fenced tests](../../../internal/providers/whatsmeow/testdata/fence_test.go)
observed **no replay**. They covered transport loss, a 503 on an open socket,
competing sends and replacements, delayed outcome recording, stale callbacks
and ACKs, shutdown during replacement, cancellation, malformed ACK, refusal
and subsequent independent work. The peer checks silence through the ordered
WebSocket close frame, not a sleep. A change to either side of this comparison
requires review on upgrades.

This is not yet a production lifecycle: durable admission, session ownership,
full device identity verification and callback fencing remain separate tasks.

## Durable recovery proof

The [journal probe](../../../internal/providers/whatsmeow/testdata/journal_test.go)
uses the real worker and `Effects.Do` with one frozen synthetic packet and a
later job on the same stream. Each case gets a new PostgreSQL schema. For crash
cases a separate process exits without cleanup at the indicated boundary. The
parent checks the committed state **before** expiring the abandoned lease, then
opens a new store and client and runs recovery.

| Fault | Required outcome, observed in ten race-enabled runs on PostgreSQL 18.6 |
| --- | --- |
| Remote drop after frame, immediate client replacement | Original job and effect uncertain, no receipt; stream blocked. |
| Process exits after the peer reads the frame, before ACK | Sending becomes uncertain; no receipt and no overtaking. |
| Process exits after successful ACK, before receipt commit | Same uncertain outcome. An ACK lost with the process is not durable proof. |
| Process exits after receipt commit, before job completion | Original done receipt survives; worker completes the job from it without transmitting. |

The fresh socket emitted no replay through its close barrier. Each case checked
the original effect key, request and outcome and an untouched later job. This
proves the tested composition with synthetic response injection, not provider
behavior under every network condition. Keep this test when moving the fence
into the eventual provider. Never use the raw same-client reconnect control as
a runtime fallback.

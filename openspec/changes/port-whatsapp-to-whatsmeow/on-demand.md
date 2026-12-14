# Task 2.4 — on-demand history, offline evidence

**Partial.** The [collector](../../../internal/providers/whatsmeow/testdata/admission/demand_test.go)
uses the pinned SDK to build real request protobufs. All replies are synthetic.
No peer message was sent, no phone was contacted, and this is not a comparison
against live OpenWA. The provider remains disabled.

## Request boundary

[BuildHistorySyncRequest](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/send.go#L581-L605)
asks for messages **before** an anchor and recommends 50 per request. Its
`oldestMsgTimestampMS` is actually Unix seconds. It dereferences the supplied
message and does not locate the newest message or determine whether a local
index has gaps. The probe requires a known, contiguous newest message with a
chat, ID, direction, positive timestamp and payload. This is an input assumption,
not proof that one exists. Never invent a current-time or empty-ID anchor.

The [fixtures](../../../internal/providers/whatsmeow/testdata/admission/demand_fixture_test.go)
count that newest message once, then request at most 50 predecessors using the
oldest confirmed row. They verify the SDK request type, chat, direction, ID,
time and count. The OpenWA adapter selects `Deep` above 100; this SDK helper
has no equivalent switch. More pages are not proof of equally deep access.

| Requested | Older messages | SDK requests built with full responses | Reference OpenWA mode |
| ---: | ---: | ---: | --- |
| 1 | 0 | 0 | ordinary |
| 20 | 19 | 1 | ordinary |
| 100 | 99 | 2 | ordinary |
| 101 | 100 | 2 | deep |
| 2000 | 1999 | 40 | deep |

The offline reference is the generated source sequence, not a second provider.
Each returned protobuf is compared to the corresponding source. Only the
ordering fields are projected into the existing `history.Ordered` function;
this does not convert or deliver a message. An explicit early-exhaustion case
returns seven of twenty, with a quoted parent from another response ordered
before its child despite their timestamps.

## What the phone still needs to confirm

These are **fixture conventions**, not guarantees of the wire protocol:

- The verified account/session/run/chat owns one outstanding request. The
  notification echoes the request ID in `originalMessageID`. If supplied,
  `peerDataRequestSessionID` must match the fixture run. The builder itself
  sets neither response field. Do not infer correlation from arrival order.
- Both protobufs say `ON_DEMAND`; their zero-based chunk numbers agree. One
  chat per chunk, at most 50 chunks, and no more unique rows than requested.
  The fixture uses distinct seconds for each message. Crossing an anchor at
  the same timestamp still needs provider ordering evidence.
- A final `COMPLETE_ON_DEMAND_SYNC_BUT_MORE_MSG_REMAIN_ON_PRIMARY` indicates a
  closed response with more available. `COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY`
  plus `endOfHistoryTransfer=true` indicates genuine exhaustion. A short page,
  100% progress, denied access, or silence alone is never exhaustion.

[Negative cases](../../../internal/providers/whatsmeow/testdata/admission/demand_limits_test.go)
include missing or foreign anchors, cancellation and expired contexts, missing
chunks, stale replies, wrong scope, conflicting duplicates, no advancement and
inconsistent terminal evidence. A disputed response cannot yield a partial batch.
Silence is simulated; it is not an offline-phone observation.

## Restart and limits

The deep fixture delivers the last chunk first, repeats it and overlaps one
message with the earlier chunk. It exits a child process midway through
request 21, with 1,001 confirmed messages. The replacement replays the
AES-GCM protected head and response transcript from a disposable PostgreSQL
schema. It reconstructs the pending request, refuses to replace it, accepts
the missing chunk and verifies all 2,000 rows. This is not an outbound send
journal or a durable production index. It does not test death before the
first response, re-upload, real media retention or replay of peer sends.

Reproduce with `BIFROST_TEST_DATABASE_URL` pointing only to disposable
PostgreSQL:

```sh
sh scripts/whatsmeow-write-check.sh --admission -run '^TestInboxDemand' -timeout=3m -count=10
make whatsmeow-admission-check
```

The existing `TestHistoryFetchFreezesCompleteOrderedBatchAndReusesIt` and
`TestHistoryFetchFailureReleasesLiveHoldWithoutDeletingTopic` separately cover
the current bridge. The probe is not wired into the worker. Task 4.9 must
preserve those guarantees, scoped choices and completed receipts.

**Next gate:** separately authorize a secondary-account experiment. Check the
newest anchor against a controlled chat, observe request correlation, terminal
flags, same-second boundaries, missing anchors, delayed replies and a truly
offline phone. Compare the complete source IDs and order at all five counts
against the reference provider without concurrent providers for the account.
Record only redacted outcomes. Do not enable the adapter on fixture results.

# Task 2.4 — on-demand history

**Blocked on live completeness.** The [collector](../../../internal/providers/whatsmeow/demand/window.go)
is exercised offline. Its synthetic pages do not prove live retrieval. The live probes below did **not**
establish retrieval of the expected predecessors. No production provider is enabled by this experiment.

## Authorized secondary-account observation — 2026-12-14 UTC

The owner authorized a live history experiment using the isolated secondary
account. A local probe verified the saved device fingerprint under exclusive
ownership, with automatic reconnect, automatic history download and the
manual history-sync receipt disabled. The first listener did not recognize a
marker pair and made no request. A replacement recognized two distinct,
ordered markers in the verified self chat. It used the second marker as the
anchor for `BuildHistorySyncRequest(..., 1)` and sent **one** `SendPeerMessage`
to the primary device. There was no contact send, Telegram worker or OpenWA
comparison. The probe disconnected; the isolated store was stopped, not erased.

| Observation | Result |
| --- | --- |
| Request | Acknowledged. No retry. |
| `ON_DEMAND` notification | `peerDataRequestSessionID` matched the returned request ID. No nonempty `originalMessageID`. No chunk number or progress. |
| Downloaded page | Non-inline encrypted payload. One self conversation, chunk 0, progress 100, **zero messages**. |
| Conversation | No end flag. `COMPLETE_ON_DEMAND_SYNC_BUT_MORE_MSG_REMAIN_ON_PRIMARY`. |

The expected predecessor was not returned. This is **incomplete**, not a
successful import or proof of exhaustion. One observation does not distinguish
self-chat behavior, request size, anchor interpretation or timing. The probe
examined the first response only. No live identifiers, payloads or marker text
are in the repository.

`TestInboxDemandPeerSession` reconstructs this shape with synthetic data. A
matching empty response reporting more must not move the cursor, post a batch
or authorize a replacement request. Its positive one-row control is synthetic.

## Authorized follow-up — 2026-12-14 UTC

The owner authorized request-size and anchor comparisons on the same secondary
account, followed by a direct-chat check. The isolated probe verified three
ordered markers per chat. Each request was sent once to the secondary account’s
primary device, not to the other participant. The probe did not run a bridge
worker. The device fingerprint still matched after disconnect.

| Chat | Anchor | Requested | Observed |
| --- | --- | ---: | --- |
| Self | Third marker | 10 | Two rows; no marker IDs matched. |
| Self | Third marker | 50 | Two rows; no marker IDs matched. |
| Self | Second marker, after a delay | 10 | Two rows; no marker IDs matched. |
| Incoming direct conversation | Third marker | 10 | Request acknowledged; no qualifying `ON_DEMAND` notification observed within 75 seconds. No retry. |

All three self-chat notifications matched via `peerDataRequestSessionID`.
Each downloaded page had one self conversation, chunk 0, progress 100 and
`COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY`, but **no** separate
`endOfHistoryTransfer` flag. The marker IDs were compared in memory, not
retained. The probe did not compare self-chat row text or compare returned IDs
across requests. Equal counts do not prove identical rows. The ID mismatch
alone cannot distinguish missing messages from representation differences.
`TestInboxDemandUnconfirmedEnd` reproduces the terminal shape with synthetic
rows. The collector refuses it rather than weakening the exhaustion check.

The direct-chat listener required three inbound markers from one sender and
excluded self-chat. No page was available to compare by ID, text or timestamp.
The timeout establishes neither an offline phone nor an empty conversation.
It does not rule out a late response or a notification outside the listener’s
filter. No serving path, provider switch or history fallback was enabled.

## Secondary lab direct-chat follow-up — 2026-12-14 UTC

One separately authorized 50-row request followed three ordered incoming
markers. The live chat was LID-addressed and the device knew an alternate
address. The lab used the live address only. The request was acknowledged.
The first inspected, request-correlated `ON_DEMAND` page matched the chat:
chunk 0, 44 rows, progress 100, no separate end flag, and an explicitly present
`COMPLETE_BUT_MORE_MESSAGES_REMAIN_ON_PRIMARY` (0). Neither expected predecessor
matched by ID, text or Unix second. A different ID representation alone does
not explain the result. The anchor itself was not expected in a before-page.

The lab counted two history notifications, no rejected sender scopes, no other
sync types and no queue overflow. It returned after inspecting one page. The
second notification's correlation and contents are **unknown**; it could be
unrelated or a duplicate. Do not infer a gap across the entire response, an
exhausted chat or a correct batch from this one page. No retry was sent. The
client exited and the isolated database stopped. `TestRedactedPage` exercises
the 44-row shape using synthetic data only.

The [secondary lab](secondary-lab.md) now observes multiple notifications for
one request in a fixed window. `TestHistoryWindow` uses synthetic time and
pages to check delayed and reordered markers, overlapping rows, duplicate
chunks, conflicting contents, missing indices and bounded collection. No
additional live request was made to validate this change. The second response
from the previous session cannot be reconstructed from its counters.

## Full-window direct-chat observation — 2026-12-14 UTC

The owner separately authorized three test sends via the existing primary
OpenWA session exclusively to the verified secondary account and one history
request from that secondary device. Each send returned a receipt and was
observed before the next. No other recipient or automatic retry was used.
The accounts were distinct; this was not a same-account provider comparison.

The secondary requested 50 predecessors of the third marker using the live
LID. An alternate address was known but not tried. Over three minutes after
acknowledgement, the lab observed exactly one history notification, correlated
at about two seconds. Chunk 0 contained 41 unique rows, **all earlier than the
first marker**. Neither expected predecessor matched by ID, text or timestamp.
Progress was 100 with explicit `COMPLETE_BUT_MORE_MESSAGES_REMAIN_ON_PRIMARY`
and no separate end flag. No rejected sender scopes, other sync types, queue
overflow, duplicate chunks or overlapping rows were recorded. The lab exited
and the private database stopped.

Stopping at the first page does not explain this run. This does not establish
why recent rows were omitted, exclude later replies or resolve the prior run's
second notification. `TestHistoryWindow/older_only` preserves the negative
result. Task 2.4 remains blocked. A useful next control would compare the same
anchor after a delay, with separate authorization and no automatic retries.
Do not infer a contiguous history by concatenating local and remote rows.

## Five-minute delayed direct-chat observation — 2026-12-14 UTC

Under separate authorization, the primary OpenWA session sent exactly three
fresh markers to the verified secondary account. Each received a gateway
receipt and was observed before the next send. After five minutes the secondary
requested 50 predecessors of the third marker once, using the live LID with a
known alternate. No alternate-address request or retry was made.

The full three-minute collection window yielded one matching notification
processed 2.944 seconds after acknowledgement. Chunk 0 contained 38 distinct
rows, **all before the first marker**, with neither predecessor matched by ID,
text or timestamp. Progress was 100, terminal type explicitly 0 (more remain),
and the separate end flag absent. No rejected scopes, other sync types, gaps,
duplicates, overlaps or overflow were observed. The lab exited and its private
database stopped. `TestHistoryWindow/delayed_older_only` uses synthetic rows.

Five minutes was not sufficient in this trial. The immediate and delayed runs
used different anchors. The successive 44, 41 and 38 row counts are not proof
of a fixed cutoff or a specific filtering rule. Before another live test,
check how the provider counts messages already available to a linked device.
Do not treat the combined local and remote history as contiguous without
independent evidence. Task 2.4 stays open.

## Disconnected linked-client observation — 2026-12-14 UTC

Under separate authorization the primary OpenWA session sent three fresh
markers exclusively to the verified secondary account. All three gateway
receipts preceded connection of the secondary linked client. This did not
test an offline phone. On connection the lab observed both offline preview
and completion, plus all three ordered pre-connection markers. Those signals
describe the session; they do not prove individual delivery paths.

One 50-row request followed catch-up, using the third marker and the live LID
with a known alternate. One correlated notification was processed 3.878 seconds
after acknowledgement. Over the full three minutes the lab saw only chunk 0:
35 unique rows, all before the first marker. Neither predecessor matched by ID,
text or timestamp. Progress was 100, terminal type explicitly 0 (more remain),
with no separate end flag, rejected scopes, other sync types, duplicate chunks,
overlapping rows or overflow. No retry. The private database stopped on exit.

`TestHistoryWindow/offline_older_only` separates catch-up success from history
verification. The observed counts now run 44, 41, 38, 35; the first run only
inspected one page. Different anchors and the lack of an independent reference
sequence prevent inferring a counting rule or continuity. Task 2.4 stays open.

## PostgreSQL reconstruction control (offline only)

`make whatsmeow-lab-check` runs [TestInboxHistoryReconstruction](../../../internal/providers/whatsmeow/testdata/admission/reconstruct_test.go)
against disposable PostgreSQL. Live, offline and historical observations are
synthetic text messages. A keyed account/session/run/chat scope selects rows;
each encrypted observation authenticates that scope and its source. Separate
connections write and reconstruct the batch. Identical repeats collapse;
conflicting protobufs under one ID block the entire batch. The existing
`history.Ordered` projection orders quoted parents before children.

A separately generated **synthetic** expected sequence checks every position
and full message for counts 1, 20, 50, 100, 101 and 2000. The 50-row split
(35 historical, 12 live, 3 offline before overlap) is deliberately hypothetical.
No missing observation is filled from the reference. A matching count with a
wrong ID, changed content or swapped order fails. So do incomplete sources,
wrong scope and tampered provenance.

This is a comparison tool, not a continuity oracle. It assumes an already
selected window, not a persistent archive or a way to select the newest rows.
It tests neither live source normalization nor availability of an independent
reference after cutover. Real provider comparison is still required. No
production schema, media storage, history fallback or worker changes.

## Request boundary

[BuildHistorySyncRequest](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/send.go#L581-L605)
asks for messages **before** an anchor and recommends 50 per request. Its
`oldestMsgTimestampMS` is actually Unix seconds. It dereferences the supplied
message and does not locate the newest message or determine whether a local
index has gaps. The probe requires a known, contiguous newest message with a
chat, ID, direction and positive timestamp. Only a correlated phone response can supply the payload. This is an input assumption,
not proof that one exists. Never invent a current-time or empty-ID anchor.

The [fixtures](../../../internal/providers/whatsmeow/testdata/admission/demand_fixture_test.go)
simulate a separate initial phone reply for that newest message, then request at most 50 predecessors using the
oldest confirmed row. They verify the SDK request type, chat, direction, ID,
time and count. The OpenWA adapter selects `Deep` above 100; this SDK helper
has no equivalent switch. More pages are not proof of equally deep access.

| Requested | Older messages | Additional predecessor requests | Reference OpenWA mode |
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

## Direct-chat investigation after the timeout

The live probe passed the third inbound event’s `MessageInfo` directly to the
builder. `TestInboxDemandIncomingAddress` verifies an incoming anchor with
both a LID and a phone-number JID in separate synthetic runs: the SDK preserves
chat, ID, explicit false direction and Unix seconds. It does **not** choose a
history address. A correct peer session with a different chat namespace still
fails closed, even when the user digits coincide. The experiment did not retain
the live address type, so it cannot establish an addressing error.

- [mautrix-whatsapp’s request path](https://github.com/mautrix/whatsapp/blob/48fd7c58901d72559c94a079df92a8ff740b792f/pkg/connector/backfill.go#L852-L951)
  prefers a saved history chat address, then a phone-addressed anchor for a
  LID portal, otherwise the portal address. It uses the same SDK builder with
  50 rows. Its one-hour pending guard is not a measured delivery time.
  [On reply](https://github.com/mautrix/whatsapp/blob/48fd7c58901d72559c94a079df92a8ff740b792f/pkg/connector/backfill.go#L978-L1008)
  it can associate a phone-addressed conversation with a LID via the device
  mapping. This is not permission to derive a number from a LID or try both.
- [mautrix collects own history notifications](https://github.com/mautrix/whatsapp/blob/48fd7c58901d72559c94a079df92a8ff740b792f/pkg/connector/handlewhatsapp.go#L367-L371)
  and [checks the downloaded type](https://github.com/mautrix/whatsapp/blob/48fd7c58901d72559c94a079df92a8ff740b792f/pkg/connector/backfill.go#L181-L206).
  Our direct listener required a non-group event, own direction, verified own
  sender, active request and `ON_DEMAND` **on the notification** before
  downloading. The timeout occurred before page validation. No rejection
  counters were captured. The [manual receipt switch](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/message.go#L938-L955)
  acts after notification arrival, not when building the request.
- [OpenWA deep mode](https://github.com/veryshyjelly/OpenWA/blob/8292e89b90c1e7053a2cd8da293cb3c76db64549/src/modules/message/message.service.ts#L718-L749)
  raises the ceiling and disables inline media. The [same adapter](https://github.com/veryshyjelly/OpenWA/blob/8292e89b90c1e7053a2cd8da293cb3c76db64549/src/engine/adapters/wwebjs-messaging.ts#L1180-L1195)
  calls [whatsapp-web.js 1.34.7](https://unpkg.com/whatsapp-web.js@1.34.7/src/structures/Chat.js),
  which starts with loaded non-notification messages and calls
  `WAWebChatLoadMessages.loadEarlierMsgs` while short. This does not establish
  how Web obtains earlier rows internally. A single phone response is not a
  comparison against Web’s combined history.

For the next authorized diagnostic, record only address classes and whether
account-scoped history evidence agrees with the live chat. Count notification
filter outcomes without downloading rejected payloads. Keep one outstanding
request, distinguish late replies from mismatches, and do not resend on timeout.
Do not relax sender, request or conversation checks to obtain a positive result.

## Offline collector rules and remaining assumptions

These are **fixture conventions**, not guarantees of the wire protocol:

- The verified account/session/run/chat owns one outstanding request. The
  notification must echo the **peer request ID**, not the local run ID, in
  `peerDataRequestSessionID` or `originalMessageID`. The latter alone remains
  a synthetic case. Reject absent or conflicting evidence. Neither chat nor
  arrival order establishes correlation.
- Both protobufs say `ON_DEMAND`. The page must have a chunk number; if the
  notification supplies one it must agree. Zero-based contiguous chunks, one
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

**Next gate:** keep task 2.4 open. Verify request addressing and the notification
filter before another controlled experiment. Establish a known predecessor by
ID and content, test delayed replies and a truly offline phone, and compare the
complete source IDs and order at all five counts against the reference provider
without concurrent providers for the account. Record only redacted outcomes.
Do not enable the adapter on fixture results.


## Candidate window validation

The SDK harness now uses the same scoped in-memory window as the candidate.
The window starts with metadata-only anchors, never local bodies. Even a
one-message import requires the phone to supply the newest row. The SDK
normally requests predecessors, so a before-only response cannot prove that
row and must fail. The pagination fixtures simulate a correlated first phone
response; this does not establish live availability. The window charges up to
32 MiB of serialized unique page evidence per run. This is not a network download limit. A caller
may supply independent known predecessors. If a response crosses a known
message without including it, changes its direction or timestamp, or claims exhaustion while
it is still missing, no cursor advances and no replacement request is allowed.
Known rows are never inserted to fill the gap. Old observations outside a
non-exhausted window need not appear in that window.

`Rows` yields detached, unordered native rows, not a frozen delivery plan.
The adapter still needs verified source coverage, authenticated page download,
durable request ownership and history conversion before worker activation.
The restart experiment uses its own encrypted test transcript, not production
persistence. No new live request was made.

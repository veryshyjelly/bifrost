# Native WhatsApp port: design and evidence

## Boundary

```text
OpenWA signed callback  ─┐
                         ├─ one selected source → durable admission → existing worker
whatsmeow device event ──┘                                      ↓
                                    frozen effects → selected sender → receipts
```

One process, one Go module, one WhatsApp provider per account. Select explicitly
in `cmd/bifrost`; absent selection means OpenWA, invalid selection fails closed.
Keep consumers' small interfaces. Move one family of SDK-shaped arguments at a
time into typed domain values, first with the OpenWA adapter still running.
Do not build a mock OpenWA HTTP server, fabricate signed webhooks, expose raw
protobufs to workflows or introduce a universal provider interface.

Keep historical payload decoders and frozen keys. New events carry the permanent
account, verified device generation, conversation, sender, direction, original
message key, event kind and mutation identity. Device generation fences stale
callbacks; it must not split the same source into fresh deduplication keys.
Resolve cross-provider equivalence only from corroborated evidence. Preserve raw
legacy identifiers and add scoped lookup aliases, never rewrite old mappings.
Two edits of one message are different events; a redelivery of one edit is not.

## Feasibility review — not proof of parity

Source inspected: [whatsmeow `c9d56b97bb4c`](https://github.com/tulir/whatsmeow/tree/c9d56b97bb4c442a549805dc8421e097ad3f72f5),
`v0.0.0-20261209130540-c9d56b97bb4c`. This is a pseudo-version, **not** a
stable release. The [exact exception](dependencies.md) covers the isolated harness only. Recheck release availability, license,
toolchain and supported APIs at selection and before rollout. Review any
exception explicitly. Preserve the [OpenWA fork](../../../docs/OPENWA-FORK.md).

| Proof needed | Candidate mechanism and reason to stop |
| --- | --- |
| Inbound crash safety | Inspect `SynchronousAck`, `AddEventHandlerWithSuccessStatus`, decrypted buffering and the distinct history path in `client.go` and `message.go`. Inject admission failures and crashes before/after commit and before ACK. [Peer receipts precede callbacks; isolated PostgreSQL recovery covers a RECENT page and distinct DM edits](admission.md). Registration of a handler alone is not evidence of redelivery. |
| Outbound ambiguity | [SendMessage](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/send.go#L456-L462) can call [retryFrame](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/request.go#L185-L217) after disconnect. [Same-client reconnect replayed a write. The isolated fresh-client fence and crash tests passed](ambiguous-writes.md). Never reconnect a retired client; close admission and drain the original effect before replacement. A caller-selected ID alone is not a receipt. Block on an unpreventable resend; seek a reviewed upstream fix. |
| History | `BuildHistorySyncRequest` needs an anchor and returns data asynchronously via `ON_DEMAND`; upstream recommends 50 at a time. Test initial sync, missing anchors, delayed, repeated, reordered and missing pages, chat boundaries and exhausted history. A timeout is not proof of exhaustion. [Offline boundary results and unverified response assumptions](on-demand.md). |
| Status | `client.go` handles encrypted `status` stanzas. No equivalent complete contact-Status listing was established. Compare a post made during disconnection against the reference refresh. A local cache alone cannot prove coverage. |
| Media | `DownloadToFile`, `UploadReader`, `SendMediaRetryReceipt` and `MediaRetry` need bounded I/O and correlation with the original media key. Test expiry with phone available and offline, cancellation, declared and actual size and no view receipts. |
| Polls and identifiers | `BuildPollVote` and `DecryptPollVote` depend on original secrets. Probe old and newly created polls, LID/phone changes, legacy quotes, edits, reactions and revocations. If required evidence cannot be recovered safely, stop. |

Start with isolated fixtures and independent test accounts, not the owner's
live identity. Compare expected effects, visible text/entities, destinations,
ordering and absence of unwanted side effects, not just successful calls.
Distinguish fixture results, recipient observations and untested cases. A
blocking experiment can end the port before a large refactor.

## Persistence and lifecycle

- Acquire existing PostgreSQL ownership before opening the device. Use a
  separate restricted PostgreSQL device store with explicit schema setup,
  version checks and independent credentials. No SQLite, implicit upgrade on
  startup, cross-database grants or changes to applied Goose history. Keep
  bridge journals in the bridge database. Test crashes between device-store
  and bridge commits; do not assume distributed atomicity.
- Pair explicitly under exclusive ownership. Bind verified self identity to
  the permanent account before admitting events or dispatch. Never import a
  Chromium profile as a native device or infer a phone from LID digits. On
  lease loss cancel reconnects, stop the client and join handlers before
  releasing ownership. Preserve readiness, authenticated bootstrap buffering,
  bounded release pause, deliberate stops and passive diagnostic `serve`.
- Persist only the protected evidence needed for message lookup, resend
  boundaries, polls and recovery. Separate device keys from application
  receipts; do not log QR material, content or keys. For native `/history`, fetch only
  on explicit choice, from the phone. Do not build a conversation archive or
  index, retain unsolicited sync pages for future imports, or reconstruct gaps
  from delivery records. Use existing identifiers as anchors and cross-checks
  only. Bound partial pages to the active request and discard them on failure,
  cancellation, expiry or successful freeze. Preserve the existing frozen batch
  and receipt rules for recovery. Keep Status expiry,
  mute and permanent skip evidence separate from regular conversations.
  Keep hash-addressed originals for unresolved work, not a second permanent
  media archive. Preserve [the existing cleanup rules](../../../docs/HISTORY-ATTACHMENTS.md).
- Preserve the original effect key, request and destination. Bind a native ID
  before sending, where applicable. Resume a frozen legacy operation only
  through a compatible path; incompatible work requires review, not automatic
  conversion. Record explicit failure vs uncertainty; late echoes, history
  and counts do not prove a send. Never retry via the alternate provider.

## Release decision

Use [the capability index](../../traceability.md) plus active changes for
[bootstrap](../wait-for-openwa/specs/go-runtime-integration/spec.md),
[release pause](../pause-for-release/) and [Kubernetes staging](../add-kubernetes-host/).
Record tested revisions, fixture names, limits, pass/fail and outstanding gaps
per capability. Test with isolated PostgreSQL and real codecs. Compare matched
ARM64 runs with the same data size, traffic, measurement window and sampling:
idle and peak working set, CPU, restart time, queue lag, duplicate/lost effects,
history and media throughput. Compare the whole replaced stack, including any
remaining Redis, not just the Go process. Separate transient sticker rendering
from persistent browser usage. No claimed savings until measured.

For a separately approved cutover: suspend automatic promotion, drain and pause
at a claim boundary, stop old writers and verify ownership released. Preserve
and verify encrypted paired checkpoints, delivery journals, media, session
state, secrets and route fingerprints. Reject unresolved incompatible work.
Start only the selected provider, explicitly link and verify the same account,
check webhooks, two-way receipts, `/status`, history, Status and restart. Keep
OpenWA stopped but recoverable. On failure stop the candidate, reconcile the
**latest** device and delivery state, then explicitly authorize one writer.
Never restore a stale snapshot over new sends or blindly roll back an image.

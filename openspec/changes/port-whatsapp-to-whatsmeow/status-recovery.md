# Task 2.5 — missed Status recovery

**Partial, offline only.** A linked device can parse a supplied synthetic
Status bootstrap page. This does not establish that the phone supplies one
on reconnect, or that a refresh can retrieve all unexpired contact posts.

## Sources are not equivalent

- [OpenWA](https://github.com/veryshyjelly/OpenWA/blob/8292e89b90c1e7053a2cd8da293cb3c76db64549/src/engine/adapters/wwebjs-status.ts#L68-L71)
  calls `getBroadcasts()` for contact Status refresh. Compare against this
  listing, not only the posts already seen by the linked device.
- [whatsmeow](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/client.go#L327)
  handles encrypted live Status stanzas. Its [history schema](https://github.com/veryshyjelly/whatsmeow/blob/226a95d9632ba31b9be3edfadc6ede5d960e7c1f/proto/waHistorySync/WAWebProtobufsHistorySync.proto#L25-L45)
  also defines `INITIAL_STATUS_V3` and `statusV3Messages`, separate from
  conversations. Neither implies a contact listing API. `GetStatusPrivacy`
  concerns sharing preferences, not posts.

## Offline evidence

Run `make whatsmeow-admission-check` against disposable PostgreSQL.
[Tests](../../../internal/providers/whatsmeow/testdata/admission/status_test.go)
use a synthetic encrypted peer notification and the existing isolated
[inbox](admission.md). The test observes the peer acknowledgement, then a
clean close without further frames. The claimed job downloads one encrypted
page over loopback, verifies its hash, size, type and chunk, and commits a
sealed copy. A second recovery under the same claim uses that copy. The SDK
parses incoming text posts with the author in either participant field,
preserving LID or phone address, ID, posting time and text. The simulated
socket sees no frame during recovery and parsing. This is not a live receipt
trace. A peer acknowledgement is not a read or view.

The fixture deliberately rejects disputed pages as a whole, including mixed
conversations, empty listings, unknown direction and conflicting authors.
Its narrow shape is not a production filter. It does not test real pagination,
media, expiry or conversion into archive jobs. The [existing archive tests](../../../internal/postgres/status_archive_test.go)
independently cover refresh races, expiry and frozen batches, not SDK parity.

## Remaining evidence

With separate operator authorization, disconnect an isolated linked device,
have a consenting contact publish a restricted test post, and reconnect while
it is available. Distinguish queued live stanzas from bootstrap rows and a
fresh listing. Compare startup and `/statuses` against the reference provider
sequentially, never with competing runtimes. Check sender-side view evidence
and receipt types, race a second post with refresh, and check expiry, mute,
unmute and clear without duplicate delivery or backfill. Record only redacted
outcomes. No page, timeout or missing listing means coverage is unproven,
not a successful empty refresh. Under the owner-approved native exception, missing listing coverage alone is not a blocker; test replay and explicit disclosure instead. Production cutover still needs separate review.

## Candidate bootstrap admission

The receiver requires a raw primary-peer envelope, explicit direction and a
consistent author per post. It normalizes the whole bounded page before the
first write, rejects conflicting duplicates and coalesces identical repeats.
A database interruption during admission still leaves the inbox envelope for
replay against live source keys. This is not an all-or-nothing database commit
or evidence that a bootstrap page is a complete contact listing.

## Refresh coverage boundary

The refresh worker requires a complete listing bound to its account, session
and job. A confirmed empty list is valid. An absent list, partial coverage or
mismatched scope fails the read without freezing or enqueueing posts. Previously
frozen batches still resume without listing again. `TestStatusArchiveRejectsUnverifiedCoverage`
checks that a later live post can still be delivered. The OpenWA adapter retains
its existing record normalization and expiry filtering. Candidate bootstrap
pages also reject conflicting authors for a single archive post ID.

The pinned whatsmeow client exposes privacy settings and receives individual
posts but has no equivalent of the gateway's complete contact-post listing.
These checks do not implement such a listing. Live and bootstrap events alone
remain insufficient evidence of a successful startup or `/statuses` refresh.


## Owner-approved best-effort behavior

The native composition has no listing dependency. Cold start and reconnect
queue no listing jobs. The owner command keeps its topic link and discloses
that missed posts cannot be checked. PostgreSQL fixtures cover replay of the
frozen reply, live delivery after the command and resuming a frozen gateway
batch without a listing client. No live disconnect test or production switch
is implied by this decision.

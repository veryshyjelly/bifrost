# Focused commit plan

Each checkbox is one proposed commit, including its own tests and documentation.
Use the bold text as the subject. Split further rather than mixing unrelated
work. Keep every commit buildable with OpenWA selected. Stop at a failed gate.

## 1. Establish the baseline and approval boundary

- [x] 1.1 **Capture provider parity fixtures.** Map the [capability index](../../traceability.md) and active changes to existing tests and missing cases. Freeze synthetic OpenWA event → expected job, effect and visible output examples, including negative side effects. No production exports. See the [reference matrix](parity.md).
- [x] 1.2 **Record the dependency and release review.** Resolve current module releases, tagged or untagged status, full source, checksums, license, Go compatibility, supported APIs and upgrade paths. Document SDK gaps separately from feature decisions. Do not add dependencies yet. See the [release review](dependencies.md).
- [x] 1.3 **Align provider policy with the approved proposal.** Only after owner approval, update `AGENTS.md`, `openspec/config.yaml` and provider guidance for the opt-in path. Record any exact pseudo-version exception separately from behavior approval. Keep default gateway and SDK pins intact.

The owner separately approved the [exact untagged revision and sums](dependencies.md)
for the isolated harness in 2.1, then authorized one secondary-account lifecycle
test. A separate authorization covered the secondary-account history probe
in 2.4. Neither authorizes messages to contacts, production pairing or cutover.

## 2. Prove the hard cases before porting workflows

Use one Go module, isolated PostgreSQL, controlled faults and an independent
non-production pairing where necessary. No production selector in this phase.

- [x] 2.1 **Pin the reviewed client in an isolated provider harness.** Check module integrity and prove a disposable device can connect, restart and disconnect without a bridge worker. Never commit device state. [Offline and authenticated lifecycle evidence](dependencies.md#task-21-device-lifecycle).
- [x] 2.2 **Prove that ambiguous writes cannot replay.** Count transport writes on lost ACK, reconnect, delayed receipt and restart. Test explicit refusal and pre-write failures separately. A second blind write blocks the port. [Unsafe same-client control reproduced; fresh-client and PostgreSQL crash checks passed.](ambiguous-writes.md)
- [x] 2.3 **Prove durable admission before acknowledgement.** Inject store and process failures around decryption, admission and ACK. Include duplicate delivery, delayed events, callbacks racing shutdown and independent history sync processing. [Isolated PostgreSQL checks passed for peer staging, concurrent writers, shutdown, lost replies, independent RECENT page recovery and ordered DM edits.](admission.md)
- [ ] 2.4 **Probe phone-only on-demand history.** Verify safe refusal when the phone cannot supply a complete batch; do not compensate with a local archive. Exercise known and missing anchors, offline phone, deep retrieval, exhausted and incomplete pages. Compare the complete available batch to the reference provider. [Blocked on live completeness: all three offline markers arrived on reconnect, but the subsequent page contained only 35 older rows. Reference comparison remains open.](on-demand.md) **Deferred until after 5.2.**
- [ ] 2.5 **Probe missed Status recovery.** Publish during a controlled disconnect and test startup plus `/statuses`, live races, expiry and no read/view receipts. Verify supplied bootstrap posts are processed and unavailable listings are disclosed, not treated as complete. Document missing posts; a complete listing is not required for whatsmeow. [Offline bootstrap replay passed; reconnect and listing coverage remain unverified.](status-recovery.md)
- [ ] 2.6 **Probe expired attachment recovery.** Re-request with protected message evidence, enforcing cancellation and byte limits. Prove retrieval does not mark read or viewed. [Synthetic group image recovery passed; live phone and protected restart evidence remain open.](media-retry.md)
- [ ] 2.7 **Prove legacy message and poll compatibility.** Exercise old quoted replies, edits, reactions, source deletion and encrypted poll votes across identifier formats and device changes. Identify unrecoverable keys explicitly. [Offline target and device checks passed; real history secret availability and old-message behavior remain open.](legacy-polls.md)

[Reusable secondary lab](secondary-lab.md): offline checks and separately
authorized observation or single-request history diagnostics. No live result
is implied by the harness.

**Implementation order (owner-directed):** defer 2.4 and 4.9 until there is a
working isolated setup. Start with 3.1–3.4, then exercise text through the worker
and port the remaining non-history capabilities. Prepare an isolated setup
using 5.1–5.2 before returning to history. Keep the original task numbers.
This sequencing change does not accept reduced behavior. Do not expose a
partial provider as ready, silently fall back or bypass a failed proof.

**Gate A:** Review the evidence table in [design.md](design.md). No broad
refactor on an unproven path. Record a blocker, not a passing test, when the
provider cannot reproduce the behavior. An exception needs its own proposal.

## 3. Establish ownership and storage

- [ ] 3.1 **Isolate native device storage.** [Restricted setup and passive checks](device-storage.md); encrypted restore remains open. Add explicit restricted PostgreSQL provisioning and version checks. Test fresh setup, denied cross-access, existing volumes, schema drift and encrypted restore. No edits to applied migrations or retained evidence.
- [ ] 3.2 **Fence native pairing and reconnect.** Implement explicit pairing under exclusive ownership, verified self identity, generation checks, logout and stop semantics. Test second-writer refusal, lease loss and key mismatch. [Isolated ownership, first-link checks and checkpoint persistence passed; live pairing and reconnect remain open.](device-storage.md#session-ownership-32-isolated-implementation) [Fresh-client supervisor tested with simulated transports.](device-storage.md#fresh-client-reconnect-supervisor-32)
- [ ] 3.3 **Resolve provider message keys without rewriting receipts.** Add account-scoped lookup evidence using additive SQL and generated queries. Reject ambiguous aliases, mismatched senders and collisions. Test existing frozen jobs and source snapshots.
- [ ] 3.4 **Normalize durable incoming events.** Adapt both sources at the ingress boundary. Test replay across provider generations, own-device echoes, order, session notices and isolation of signed HTTP ingress from native events.

## 4. Port one workflow family at a time

For each slice define narrow consumer-owned values, retain legacy decoders,
adapt OpenWA first, then run the same behavioral fixtures through both paths.

- [ ] 4.1 **Relay text, quotes and explicit read receipts.** Preserve formatting, reply targets, edit-independent send keys, partial sends, separate `/read` and no reads on passive delivery.
- [ ] 4.2 **Resolve rosters, aliases and mentions.** Verify LID/phone provenance, group membership, picked identities, copied mentions and restricted-bot fallback without changing rendered names.
- [ ] 4.3 **Refresh contact and group metadata.** Preserve permission reporting, frozen picture bytes, photo receipts, coalescing, retry budgets and cron behavior.
- [ ] 4.4 **Recover incoming media within bounds.** Preserve Telegram-first retrieval, confirmed cache misses, protected originals, missing-media notices, temporary cleanup and 24-hour eligibility rules.
- [ ] 4.5 **Send native attachments and structured messages.** Exercise voice, audio, documents, video, photos, locations, contacts, reply metadata, captions and definitive-refusal fallbacks.
- [ ] 4.6 **Verify sticker and caption parity.** Retain the complete 1,000,000-byte WebP budget, animation timing, destination limits and cached conversions. Verify actual recipient rendering and conditional caption clearing, not just acceptance.
- [ ] 4.7 **Apply edits, reactions and revocations.** Exercise `/delete`, `/react`, owner Delete/Keep, former-topic rules, late events and refusal without destructive replacement.
- [ ] 4.8 **Bridge polls and vote updates.** Verify poll creation, encrypted inbound votes, outgoing selections, toggle, clear and missing-secret behavior on old and new polls.
- [ ] 4.9 **Assemble and resume phone-only history batches.** Limit staging to one authorized request. Discard partial pages when the fetch ends; freeze only a verified complete phone response before posting. Test unavailable history with no local fallback and release the live hold. Test 1/20/100/101/2000, Skip existing, Import all, Cancel, ordered quotes, holds and uncertain sends. **Deferred until after 5.2.**
- [ ] 4.10 **Reconcile passive Status refresh.** Skip unsupported automatic listing on whatsmeow, explain the limitation on `/statuses` and retain OpenWA refresh. Preserve posting time, media, deduplication, author mutes, controls, expiry and never backfill skipped or cleared posts.

## 5. Integrate and qualify the candidate

- [ ] 5.1 **Compose opt-in native run and diagnostics.** Keep `serve` passive, adapter selection exclusive, owned bootstrap unready until verified, Telegram activation and migration checks unchanged, release pause bounded. Test cold start, duplicate input and restart through the worker.
- [ ] 5.2 **Stage native Compose and standalone Helm profiles.** Render both paths, test diagnostic and offline phases, retain legacy volumes, enforce one writer and verify the native profile boots without a gateway or gateway-only Redis.
**Before qualification:** return to 2.4 and 4.9 here, after the isolated setup.

### Full qualification (all capability evidence required)

- [ ] 5.3 **Rehearse transfer and rollback.** Use synthetic retained state. Compare account fingerprints, bindings, routes, guards, jobs, frozen bytes, keys and receipts before/after. Inject failure after a new confirmed send; reconcile forward without replay or stale restore.
- [ ] 5.4 **Publish the parity and resource report.** Recheck provider releases and every fixture, record missing evidence, compare matched ARM64 idle/load and recovery runs. Run `make spec-check`, `make check` with isolated PostgreSQL, `make helm-check` and real codec tests. Review pressure and peaks as well as idle memory.

**Gate B:** Require explicit owner review of the evidence and the unresolved-work
inventory. Only then propose a separate infrastructure PR for Cantor (manual
promotion, scoped credentials, monitoring, pause, checkpoints and rollback).
No automatic switch on merge. A default change, removal of legacy services or
retirement of retained state is outside this plan.

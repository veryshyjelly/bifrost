# Runtime composition

Native deployments can set `BRIDGE_BIND_HOST=127.0.0.1` to restrict the HTTP
listener to loopback. Both `run` and passive `serve` use this optional IP literal;
omitting it preserves the existing wildcard listener used inside Compose and Kubernetes.

For staged deployment and recovery, see [Kubernetes](KUBERNETES.md).

The workflow graph is now composed in `cmd/bifrost/runtime_services.go`: native text/media delivery, commands and callbacks, bot registration/provisioning, route transitions/retirement, mentions, history, metadata/cron, Status, reactions/polls/edits/revocations, notices and cleanup. Construction starts no provider requests, worker or scheduler. Duplicate job-handler registrations fail rather than replace another workflow.

The isolated PostgreSQL fixture exercises the assembled graph through hosted logout, local identity verification, webhook settings, topic creation and a native incoming message. Repeated ingress keeps one copy. Management actions dispatch through their specialized handlers before generic preference commands, including history and contact creation; reports use the native `control-sync-report` kind.

Bootstrap consumption is restricted to bot setup/menu jobs, leaving ordinary ingress pending. Dispatch clients require a confirmed local identity check for the current encrypted credential revision and callback configuration. A Telegram-only routing override (`TELEGRAM_CALLBACK_URL`) changes the address used for setup and startup refresh, not the journal key based on `BRIDGE_CALLBACK_URL`. This prevents callback refresh from queuing behind older settings work. Cached identities, registration and Start do not establish readiness. Bootstrap refuses failed/uncertain setup instead of replaying unknown logout work. The ordinary worker is started only after webhook setup completes for the current credentials.

PostgreSQL runtime ownership uses a dedicated pooled connection holding a session advisory lock. A second Go runtime for the account is refused. Connection loss invalidates ownership; the lifecycle must stop work before releasing its lock, and an unconfirmed unlock closes the session instead of returning it to the pool. Separate database copies do not coordinate ownership: stop previous paired writers before moving an account. [pgx connection lifetime](https://github.com/jackc/pgx/blob/master/pgxpool/conn.go) defines the underlying acquire/release behavior.

Explicit `run` configuration is separate from diagnostic configuration. It requires the permanent identity, provider credentials and owner scope, preserves the existing history/media/delivery-interval defaults and redacts credentials when formatted. Diagnostic `serve` remains non-dispatching.

`run` holds account ownership throughout startup and shutdown. It exposes authenticated durable ingress while setup buffers ordinary work, checks the OpenWA session and retained self identity, completes bot migration/setup, then rechecks each native local bot and refreshes its webhook without dropping updates. Restart preserves the original master ciphertext and refuses a changed token. OpenWA setup owns the exact callback URL, clears filters/extra headers, restores signed delivery of the supported events and refuses duplicate ownership. Unrelated subscriptions are preserved.

Only after setup succeeds does the runtime start its single fenced worker, persistent metadata cron and durable Status startup refresh. Queue admissions preserve `DELIVERY_INTERVAL_MS` pacing; no wait consumes a job lease or provider attempt. Notice expiry already uses durable scheduled jobs. `/readyz` returns 503 during setup/shutdown and 200 after configuration; `/healthz` remains liveness. Lost PostgreSQL ownership cancels the worker/scheduler, joins them and shuts down ingress before releasing its session.

The isolated native fixture tests signed ingress buffering, duplicate delivery, restart, unchanged credentials, local verification on every restart, second-owner refusal and termination after its ownership connection is killed. Applied schema history and read-only retained-state checks remain intact. Between claims, the worker checks for [delivered media](HISTORY-ATTACHMENTS.md) eligible for expiry.

## Local release pause

Only a ready `run` accepts `POST /v1/release/pause` from a loopback TCP peer
with the existing admin bearer token. HTTP 204 means the single worker reached
its next claim boundary and will not claim for 90 seconds. HTTP 409 means no
acknowledgement: defer the release. Never infer permission from a timeout or a
status snapshot. Use a short local deadline and begin a reviewed single-writer
replacement immediately. API readiness, authenticated ingress and lease
monitoring stay active. No job, receipt or durable preference is changed. If
replacement is abandoned the same worker resumes; restart clears the pause.
This is not a backup fence: it does not stop ingress or other database writes.

## Cold boot

While OpenWA is unavailable or the configured session is not ready, `run`
retains ownership, monitors the lease and buffers authenticated ingress. It
stays live but `/readyz` returns 503. Read-only session probes have a 15-second
deadline and back off from one to 30 seconds, honoring longer provider delays.
Only after readiness does the ten-minute identity and callback setup budget
begin. A wrong session, malformed result or permanent refusal fails startup.
A stopped, failed or unpaired session may need operator action in OpenWA;
Bifrost never starts or re-pairs it. Inspect prolonged not-ready alerts.

## Isolated whatsmeow runtime composition

Neither `run` nor `serve` selects `runNativeRuntime`.
It requires a separate history provider and refuses OpenWA URL/key
configuration. Native Status uses live and bootstrap events only; see
[Status recovery](STATUS-ARCHIVE.md). No empty response substitutes for
missing native data. The existing deployment and production login are unchanged.

The device supervisor holds both database leases across reconnects. It loads a
fresh device, binds the bounded media client and authenticated event buffer,
then drains committed inbox rows before starting the HTTP and worker lifecycle.
A blocked handoff retains the row and stops startup or cancels the active run.
Telegram bootstrap and verification still gate readiness. The native listener
rejects OpenWA callbacks and never registers a gateway subscription. Shutdown
joins the worker and inbox reader before reloading; an acknowledged release
pause keeps its original deadline across reconnects.

The HTTP lifecycle fixture uses a synthetic session and Telegram server. The
isolated device-store fixture tests ownership and offline rejection separately.
These are not a live paired-session rehearsal or a production cutover gate.

### Native two-way text rehearsal

`TestRuntimeLifecycleNativeWithoutGateway` uses an isolated PostgreSQL schema,
a loopback Telegram Bot API server and a simulated whatsmeow transport. It
admits duplicate group text during bot verification and checks the resulting
Telegram topic mapping. The same running worker receives a quoted owner reply
through the registered HTTP webhook. It rejects a bad secret and does not relay
a non-owner update. The native sender must preserve the source stanza, author
and quoted body. Passive ingress must not send a read receipt; the separate
read job after the reply must persist exactly one receipt.

The test pauses claims before shutdown, reacquires ownership with a fresh
sender and replays both inputs. It checks committed job counts and no repeated
send, receipt or hosted logout. This is not live Telegram delivery, a real
WhatsApp write, a paired socket restart or authorization to drain a captured
secondary inbox. No production selector or credential changes are involved.

The isolated lifecycle fixture loads `config.LoadNativeRuntime` rather than
constructing gateway settings and clearing them afterward. It requires the
permanent account, nonzero bridge key and usual Telegram identity, plus
`BIFROST_DEVICE_DATABASE_URL`, `BIFROST_EXPECTED_PHONE` and `BIFROST_SESSION_ID`
(the stable delivery namespace, **not** a new session on each restart). It
rejects OpenWA connection and webhook settings. The internal paired entry point
checks the expected phone and saved fingerprint under ownership instead of
accepting a caller-supplied fingerprint. Retained configuration checks are not
relaxed. Neither environment settings alone nor a successful fixture enable
native dispatch in the production binary.

### Secondary-only lab build

The `native_lab` build tag enables a separate `run-native-lab` command only
for an explicitly enabled `secondary-lab` session. It opens existing stores,
checks identity and pairing, and enters the owned native worker. It cannot
initialize or pair a device. The ordinary binary refuses this command. The lab
has no phone source for the newest history row and therefore fails new fetches
without local substitutes. It is not a production selector or parity claim.

### Public ARM64 bridge builds

The checked `main` push publishes the bridge to
[`docker.io/veryshyjelly/bifrost`](https://hub.docker.com/r/veryshyjelly/bifrost).
`git-<full commit>` identifies the build and `latest` follows the current main
head. Both are **Linux ARM64**. For deployment, use the exact `@sha256:…`
from the successful `Docker Hub sha256:…` verification job, not a tag. That
job has neither a checkout nor registry credentials. It checks the public
manifest, architecture and source revision. Publication does not deploy it.

`cache-arm64` is a BuildKit registry cache, **not a runnable image**. A missing
cache causes a cold build. The cache includes intermediate layers: archive
only the reviewed public files (`Dockerfile`, `go.mod`, `go.sum`, `cmd/bifrost`,
`internal`, `migrations`). Never include a working tree, build credentials,
private module credentials, local configuration, databases, media or session
state. The secondary lab keeps its separate workflow.

For maintainers: limit the GitHub `dockerhub` environment to the `main`
branch. Store a dedicated Docker Hub read/write token (no delete) there:

```sh
gh secret set DOCKERHUB_TOKEN --repo veryshyjelly/bifrost --env dockerhub
```

The command prompts for the value. The first push can create the public
repository; if creation is not permitted, create it explicitly in Docker Hub.
Existing private repositories are never made public. Pull requests, forks,
manual runs and other branches do not publish. If authentication or transfer
fails, fix the cause and rerun the original current-main push, not a dispatch.
Review the matching importer workflow pin before activating a CI change. Keep
the previous release until the new digest is independently verified.

### Retained-account native transition (manual promotion only)

The normal build exposes `pair-native`, `check-native`, `inspect-native`, `retire-native` and `run-native`.
These commands are disabled in the secondary build. Neither `run` nor `serve`
switches provider. This is an explicit transition for a previously activated
import with a verified self identity, not provisioning for an empty database.

Before stopping any writer, verify that the production ARM64 image was built
for the exact reviewed main revision and imported by digest. In the hosted
workflow, `candidate-bifrost` runs only on a push to main. Neither passing
pull-request checks nor a manual dispatch produces that candidate. If the
push run is missing, leave the current bridge online. Do not substitute the
secondary image or a previous digest.

Before a transition, verify the recent queue, unresolved receipts, route digest,
current paired-session and delivery checkpoints, retained volumes and rollback
plan. Stop automatic promotion and quiesce writers. Stop the gateway without
logging out. Keep the original account ID, key, Telegram credentials, archive,
media and database. Apply the reviewed additive migrations explicitly, provision
the isolated device login and verify its SDK and inbox schemas. For a newly
provisioned empty device database only, use the matching `native-store`
binary with `BIFROST_DEVICE_DATABASE_URL` and run `init`, `check`, `inbox-init`,
then `inbox-check` in order. Stop at the first failure. For an already prepared
store, use `inbox-check` without initialization. This checks the schema, not
the phone binding. Never copy a secondary device into this account. Keep unknown deliveries for review.

Use `BIFROST_NATIVE_TRANSITION=retained-account`, `BIFROST_SESSION_ID` from
the original session, `BIFROST_RETAINED_WEBHOOK_SECRET` from the original
webhook secret (verification only), `BIFROST_DEVICE_DATABASE_URL` and the
independently confirmed `BIFROST_EXPECTED_PHONE` in international digits.
Use the original bridge and Telegram settings without OpenWA environment
variables. The native listener does not accept gateway callbacks.

Run `pair-native` once from a private operator host with `qrencode`, a private
controlling terminal and secure access to both databases. The runtime container
does not include the QR tool. Confirm `PAIR PRIMARY` and scan from the primary
phone. Use a private terminal on the database host or a low-latency connection;
redirect any SSH forwarding process stdin from `/dev/null` so it cannot consume
the confirmation. Do not log, screenshot or forward the QR. Migration 50 is
required. A saved QR checkpoint is **not** success: keep the terminal open for
the fresh authenticated connection and 30 seconds of encrypted inbox capture.
No handoff, dispatch or history download runs during observation. Require the
final checkpoint verification and confirm the new device remains visible on
the phone before handing ownership to Kubernetes. On interruption inspect both
stores; never reset or retry blindly. `check-native` verifies the checkpoint
offline while workers are stopped. Only `run-native` starts the fenced worker.
Compare group-route fingerprints, test both directions and inspect receipts
before considering a transition complete. New history fetches fail closed;
Status recovery is best effort. On rollback stop the native writer first,
reconcile new effects against the latest database and preserve both sessions.
Never restore a stale snapshot or run both providers concurrently.

#### Inspect the encrypted native inbox

With both writers stopped, use `bifrost inspect-native` with the same private
retained settings as `check-native`. This takes both ownership leases and
checks the pinned account and phone. It scans sealed inbox rows in sequence
without connecting, writing receipts, updating SDK markers or starting workers.
Only trust a complete scan (final completion line and zero exit). The result
is a sequence number and a classification, not a message dump.

- `validated` means local parsing succeeded, not database admission or delivery.
- `ignore` means unsupported authenticated chat content, including multicast
  application messages. Runtime commits only the deduplication marker and
  releases the payload. Later messages in the same chat or Status feed proceed.
  Previously held rows are evaluated on replay. Inspection changes nothing.
- `setup-complete` is SDK-only. `requires-sdk`, `protocol-review` and
  `sdk-pending` require work that this command does not perform.
- Invalid evidence, conflicting identity, ambiguous protocol content and
  storage failures are not safe to skip. Inspect these before resuming.

Review `internal/providers/whatsmeow/schema.go` on every SDK bump. The
message descriptor test checks inventory coverage and exercises unsupported
fields in direct, group and Status traffic. It does not prove live parity.

#### Retiring a rejected first link

This is not normal re-pairing. Stop all writers including the gateway, verify
the failed link is absent on the phone, inspect both databases and reconcile
work first. Keep the original gateway session. Use the same retained settings,
independent phone check and reviewed build with migration 50, then run
`retire-native` privately and confirm `RETIRE FAILED PRIMARY`. This performs
one live login probe, not a logout request. Only an SDK login-time 401 before
any authenticated connection, with the matching checkpoint and no inbox,
pending sync, message key, read receipt or media evidence, permits retirement.
An old log line, unavailable phone, ambiguous error or timeout is insufficient.
If anything is uncertain, stop and inspect both stores; do not retry blindly.

A successful command moves the original binding into `native_failed_links`
with both timestamps and rejection code. It never deletes device material.
Verify the retired fingerprint, absent active binding and retained SDK device.
With writers still stopped, have the database administrator quarantine the old
**device database only** under a unique archive name with connections disabled,
preserving its keys and original login material. Prepare a separate empty
`bifrost_device` database with the existing restricted role, isolation and
schemas (not the full cluster bootstrap). Never copy session rows or modify
the bridge database, its keys, routes or receipts. Only then use `pair-native`.
Do not use this procedure for a previously active device with native work.

### Private recipient retries

A WhatsApp server acknowledgement does not prove that the recipient's phone
could display a message. In `run-native`, a private recipient can ask WhatsMeow
to retry a recent outbound relay packet on that one device, under its original
message ID. This is not an operator job retry. Nothing is re-enqueued, uploaded,
marked read or written to the delivery ledger. The SDK handles the protocol
response. The `native private retry authorized` log records only the retry
count, not a successful response or proof the phone displayed the message.

The same connected client must still have the exact packet in its 256-entry
SDK cache. Bifrost keeps only acknowledgement metadata, a packet digest and
per-device counters for at most 256 private sends. Eligibility expires after
10 minutes. Both the original destination and the address actually used by
WhatsMeow must match. Phone/LID equivalents require the device store's
mapping in both directions. Allow increasing counts 1–4 per device, at most
five devices per packet. An early request can wait briefly for the worker to
commit the original effect, mapping and job. Missing or uncertain outcomes,
edits, deletions, group or self requests, an acknowledged release pause and
lost ownership all prevent authorization.

A disconnect or deployment starts a fresh cache. No SDK retry store is
enabled, and Bifrost cannot recover old placeholders by restarting. Do not
replay a confirmed or uncertain delivery as a workaround. If a recipient still
sees “Waiting for this message”, confirm with them before intentionally
sending a new copy.

### Native protocol boundary

The encrypted inbox is a crash journal, not a replacement for whatsmeow's
protocol handler. New entries wait for the SDK's post-dispatch buffer clear;
app-state shares also wait for the asynchronous SDK write. A standalone group
setup child never becomes a relay job. Before connecting, an interrupted setup
can be replayed through the pinned fork's `RestoreBufferedDistribution`. The
SDK validates standalone content, processes the distribution offline and
refuses replacement. Bifrost owns only the transaction and journal marker.
Recheck SDK buffer-clear ordering and the recovery fixture on each upgrade. An interrupted
setup with an existing session requires review, not blind replay.

Verified unsupported chat content (including business templates, multicast
messages, view-once media and unsupported Status templates) is ignored without
holding later traffic. Private media is never downloaded or forwarded.
Ordinary V5 and V6 text polls use the existing poll relay; quizzes, hidden
participants and dynamically extensible polls are not converted into ordinary
polls. Protocol, evidence, identity and database failures still stop admission.
A fatal handoff logs the local sequence, stage and a fixed error category
without raw errors.

Verified unsupported content is discarded. If the local parser cannot safely
classify a packet, the runtime requires SDK completion before isolating that
row. Its existing encrypted record retains the original envelope and payload
plus an authenticated completion flag because WhatsMeow expires old markers.
No second payload is stored. The reader passes isolated rows in this generation,
including for subsequent messages in the same conversation. A new generation
rechecks them once; a newly supported message can therefore arrive late.

Owner `/status` and authenticated `GET /v1/status` report `nativeInboxIsolated`
(the number set aside this generation) separately from `nativeInboxBlocked`
(the reader is waiting for SDK completion). Neither is a connectivity probe.
No manual skip or restart is needed for isolated rows. Inspect offline under
exclusive ownership if necessary; never clear markers by hand. Identity,
evidence, SDK execution and persistence failures do not qualify for isolation.

A previously admitted chat message can return inside a new WhatsApp envelope
with a different timestamp. After verifying the same account, device, session,
chat, stanza and sender, Bifrost compares the content using the first admission
time, including the sealed media descriptor's posting time. Both timestamps
must be valid. An exact match creates no new job and never changes the original
source, mapping or receipt. This does not apply to mutations.

For native Status, live and initial-sync redeliveries also use the first
admitted posting time. Both times must be valid. The entire job except
`data.postedAt` must match, and any sealed media descriptor must match at the
original time. A fresh envelope cannot extend expiry, restore a skipped or
cleared post, or cause another send. A conflict in the remaining identity or
source evidence still stops admission and logs `reason=identity-conflict`
without message data. This category alone does not identify the differing
field. Preserve the encrypted row and receipts for review; never skip it by hand.

A missing mutation target with neither a native key nor retained source/copy
evidence creates no job or alias. Known incomplete targets, conflicting
identity evidence and unsuccessful queries are not treated as absence.

For the sustained isolated test, set `BIFROST_TEST_PG_BIN` to a disposable
local PostgreSQL installation's bin directory and run as a non-root user:

```sh
BIFROST_TEST_INBOX_SOAK=2h go test -count=1 -timeout=135m -v \
  ./internal/providers/whatsmeow/devicestore -run '^TestIsolatedDeviceStore$'
```

Confirm the traffic subtest ran (not skipped). Each cycle reacquires the
leases, interrupts one handoff after commit, and checks replay, ordering,
marker clearance and job totals without connecting to either provider.

Connection failures 500 and 503 use the existing one-to-thirty-second backoff.
The old client shuts down before a fresh generation loads. Logout, replacement
and ownership loss still stop the supervisor. Transport retries do not grant
permission to replay uncertain application sends.

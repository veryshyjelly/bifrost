# Provider release review — 2026-12-13 UTC

**Decision (2026-12-13 UTC):** After merging [PR #6](https://github.com/veryshyjelly/bifrost/pull/6),
the owner explicitly approved the exact untagged version, full commit and both
checksums below for the isolated harness only. This is separate from [plan
approval](https://github.com/veryshyjelly/bifrost/pull/5). It does not authorize
pairing, production selection, distribution, behavior changes or cutover.

## Candidate for an isolated harness only

| Item | Reviewed value |
| --- | --- |
| Module | `go.mau.fi/whatsmeow` |
| Version | `v0.0.0-20261209130540-c9d56b97bb4c` (no versions returned by `go list -m -versions`, no Git tags) |
| Source | [tulir/whatsmeow](https://github.com/tulir/whatsmeow/tree/c9d56b97bb4c442a549805dc8421e097ad3f72f5) commit `c9d56b97bb4c442a549805dc8421e097ad3f72f5`, tree `7c9a0709556fc81279351fb62886086769ee71bb` |
| Module sum | `h1:cHFuSba3kU+Gxin65lSaOGW1Qubrz3ShQovXpz1zQKo=` |
| go.mod sum | `h1:UKPKm+xfnWFYwiLWl+P23/D7gJhTdhmu4JxN21nV9vA=` |
| Verification | [Go checksum database entry 73225556](https://sum.golang.org/lookup/go.mau.fi/whatsmeow@v0.0.0-20261209130540-c9d56b97bb4c) matches both sums. The commit time and prefix match the pseudo-version. |
| Go | Module declares Go 1.26.0, toolchain 1.27.4; Bifrost uses Go 1.27.4. Test harness compiled on Go 1.27.4 (darwin/arm64). |
| Exception | **Approved for the isolated harness only.** Any different untagged revision needs fresh review and explicit approval. |

The candidate [license](https://github.com/tulir/whatsmeow/blob/c9d56b97bb4c442a549805dc8421e097ad3f72f5/LICENSE)
is MPL-2.0. It imports [go.mau.fi/libsignal v0.2.3](https://github.com/tulir/libsignal-protocol-go/tree/03c2c1abfa7f522c1477f035fefb0e86b370075e)
(GPLv3, including imports in `send.go`) and [go.mau.fi/util v0.11.1](https://github.com/mautrix/go-util/tree/c30d50a1b7f2d91b7b770bf45ccd80a2d67ed4b6)
(MPL-2.0). Bifrost's own MIT license is not a license for every linked
component. Review the final dependency graph, notices and corresponding-source
obligations before distributing any linked binary or image. No license change
or distribution decision here. The harness raised `x/net` (v0.61.0 → v0.62.0) and
`x/exp` (October → November 2026). Its loopback peer uses the client's existing
`github.com/coder/websocket` dependency at v1.8.15. `go mod verify` passed.

## Approved fork for task 2.3

[Owner fork PR #1](https://github.com/veryshyjelly/whatsmeow/pull/1) applies one
optional persistence patch directly to the approved base above. The table
identifies the **patch commit**, not a moving branch or future merge commit.
After both PRs merged, the owner separately approved the exact pseudo-version,
commit and both sums below **for isolated integration only**. A versioned
`replace` retains the reviewed `go.mau.fi/whatsmeow` base and import path.
This does not authorize live pairing, production selection or storage migration.

| Approved replacement | Value |
| --- | --- |
| Replacement | `github.com/veryshyjelly/whatsmeow v0.0.0-20261213173331-226a95d9632b` |
| Commit | [`226a95d9632ba31b9be3edfadc6ede5d960e7c1f`](https://github.com/veryshyjelly/whatsmeow/commit/226a95d9632ba31b9be3edfadc6ede5d960e7c1f) |
| Module sum | `h1:diwEyWhN6NZBz/zMXB6zgdSjWYJGDilEBmzAYN8LqOA=` |
| go.mod sum | `h1:UKPKm+xfnWFYwiLWl+P23/D7gJhTdhmu4JxN21nV9vA=` |

Resolved with `go mod download -json` outside the bridge module. Verify against
[the checksum database](https://sum.golang.org/lookup/github.com/veryshyjelly/whatsmeow@v0.0.0-20261213173331-226a95d9632b).
No module, schema, license or toolchain changes in the patch. The distribution
review above still applies.

**Maintenance:** Keep only generic SDK hooks in the fork. Compare each upstream
base and patch diff, rerun fork race tests and vet, then review the exact new
hash and sums before updating Bifrost in a separate PR. Do not float on `main`
or let routine dependency updates silently advance the base. Re-run both
transport gates and dependency checks on every replacement. Remove it when a
reviewed upstream release passes the same tests. Squashing or rebasing changes
the revision and requires a fresh review.

## Task 2.1: device lifecycle

### Offline regression test

[TestDeviceRestartAfterInterruptedHandshake](../../../internal/providers/whatsmeow/harness_test.go)
runs with `BIFROST_TEST_DATABASE_URL` set to a disposable PostgreSQL instance:

```sh
go test -race -count=1 -v ./internal/providers/whatsmeow
```

On PostgreSQL 18.6, the real client opened a loopback WebSocket, sent one
handshake frame and failed closed on disconnect without persisting a login.
The test then saved a synthetic device, closed the pool, reloaded its identity
from a new pool without upgrading the schema, and repeated the interrupted
connection. Only a temporary test schema is used. No worker, remote service,
QR material or production configuration is involved. The Linux ARM64 bridge
build still links the default SDKs, not whatsmeow or libsignal.

### Authorized secondary-account test — 2026-12-13 UTC

**Passed for 2.1 only.** The owner separately authorized one isolated pairing,
restart and idle measurement. A local probe built against `d8e3e7c` with the
module and sums above used Go 1.27.4 on macOS ARM64 and a dedicated PostgreSQL
18.6 store. The probe ran outside the bridge, with a database ownership lock,
no worker or Telegram client, automatic reconnect disabled except for the
pairing protocol's login transition, and no history downloads or chat sends.
This was a manual observation, not a CI test.

1. Starting in resume mode with an empty store was refused before connecting.
2. The owner scanned one local QR. The client reported `Connected`, passed
   `IsConnected` and `IsLoggedIn`, and the saved device matched the in-memory
   identity. The probe deliberately disconnected, verified the closed socket
   and exited.
3. A **new process** required exactly one stored device. It checked a private
   fingerprint of the device JID, identity public key and Noise public key
   before connecting and again after authentication. It had no QR flow. The
   same device authenticated, stayed connected for 35 seconds and disconnected
   deliberately. Both processes exited successfully. The test database was
   stopped, not deleted; disconnect was not logout.

After four seconds of settling, 30 samples of the resumed process spanned
29.36 seconds. Mean and highest sampled RSS were both 31.56 MiB at the reported
precision. The change in process CPU time divided by elapsed time was about
0.034% of one core. These `ps` measurements exclude PostgreSQL, the pairing UI
and the bridge. This is **not** a comparison with OpenWA, a load test, or an
estimate of savings on Cantor. It does not establish crash recovery, message
safety or provider parity. No QR, account identifiers, fingerprints or device
state are included in this repository.

## API findings, not feature decisions

The following findings are from source inspection, not the lifecycle test.

| Area | Available surface | Evidence still required |
| --- | --- | --- |
| Device | `GetQRChannel`, `ConnectContext`, `Disconnect`; `store/sqlstore.NewWithDB` wraps `*sql.DB` without upgrading. `New` calls `Upgrade` implicitly. | Use pgx stdlib with restricted PostgreSQL credentials and explicit offline `Upgrade`. Check `whatsmeow_version` before use; fence pairing and reconnect. |
| Admission | `client.go`: `SynchronousAck`, `AddEventHandlerWithSuccessStatus`; `message.go`: separate history notification, receipt and download paths, including manual flags. | Crash around durable admission, decrypt buffering and ACK. A successful callback does not establish redelivery of history. |
| Send | `SendMessage`, `BuildEdit`, `BuildRevoke`, `BuildReaction`, `MarkRead`. `send.go:459` calls `request.go:185` `retryFrame` on disconnect; it can wait five seconds for reconnect then write again. | Count frames under controlled failure. Default auto-reconnect is enabled. Prove no replay, including explicit reconnect; block and seek an upstream fix if necessary. |
| Identity and media | `GetGroupInfo`, `GetProfilePictureInfo`, `sqlstore` LID map, `UploadReader`, `DownloadToFile`, `SendMediaRetryReceipt`, `DecryptMediaRetryNotification`. | Verify identity provenance, bounded streams, phone availability, no unintended receipts, caption clearing and actual sticker rendering. |
| History and Status | `BuildHistorySyncRequest` needs an anchor; `ON_DEMAND` is asynchronous. `client.go` handles encrypted Status; `GetStatusPrivacy` is not a post listing. | No complete missed-Status listing established. Compare disconnected posts and full history pages, including no anchor. Timeout is not exhaustion. |
| Polls | `msgsecret.go`: `BuildPollCreation`, `BuildPollVote`, `DecryptPollVote`; `message.go` stores historical secrets. | A stored message ID does not establish possession of the old poll secret. Test old and new polls independently. |

See the [fault plan](design.md) and [reference matrix](parity.md). An SDK gap
blocks that capability; it does not authorize changing the contract.

## Default stack: observed releases vs retained pins

- [OpenWA SDK](https://github.com/veryshyjelly/OpenWA/tree/6ef0ab6e9d82751c62aefe93767ec1497ccefe6a/sdk/go): `github.com/veryshyjelly/OpenWA/sdk/go` v0.11.1, current and latest stable. Annotated tag `sdk/go/v0.11.1` resolves to `6ef0ab6e9d82751c62aefe93767ec1497ccefe6a` (MIT, Go 1.22).
- [Gateway](../../../docs/OPENWA-FORK.md): reviewed fork `8292e89b90c1e7053a2cd8da293cb3c76db64549` (MIT, base 0.30.1). Upstream `rmyndharis/OpenWA` has v0.37.0 at `b37b04b8a41228fd8fbb0a011dcef70dbd4173a2`. A separate fork update must preserve bounded passive media, mention identity and boot recovery patches. Do not substitute the upstream tag.
- [Telegram client](https://github.com/go-telegram/bot/tree/b24bdbddd2aa80935f5140b1c6aabcb653d2840b): `github.com/go-telegram/bot` v1.28.0 `e0d07f1649c861ceb85edd1bbcda7f44379c9951` pinned; v1.31.1 `b24bdbddd2aa80935f5140b1c6aabcb653d2840b` latest stable (both MIT, Go 1.18). Review the Bot API 10.5 `GetMe` return type change to `*models.BotFullInfo` and retest managed-bot setup, membership, menus and webhooks before updating.
- [Official local API server](https://github.com/tdlib/telegram-bot-api): 10.4 `7232881b39dfcd048a0d569f1983c5184249ee05` pinned; 10.5 `5df614c91dab8662cfbb24a501ec89949fdcfebb` observed in CMake (Boost Software License 1.0, no Git tags). Review the exact server and TDLib submodule together, separately from the client. Never build from a moving branch.

Go module checksums (module, then go.mod) for the default clients:

```text
OpenWA v0.11.1  h1:p+nf98jbgNz/iCmQeRce751cy4vV4xAoCv9JPfcxHFQ=  h1:jrsPzDerxZ/L2ni2wVjf7NEWmOBOOZ9qu2Z+p0YZzUg=
bot v1.28.0     h1:T1IEg/lnYRVkyHzWGTE0iJ30bt3AfjPCEHRgoZ0htts=  h1:i2TRs7fXWIeaceF3z7KzsMt/he0TwkVC680mvdTFYeM=
bot v1.31.1     h1:+RO3TnxYgJ8f7cuxyw3FCRH2eI9BBSvxrJrKdE9P1Qk=  h1:i2TRs7fXWIeaceF3z7KzsMt/he0TwkVC680mvdTFYeM=
```

Repeat discovery outside the checkout with `go list -m -versions MODULE@latest`,
`go mod download -json MODULE@VERSION` and `git ls-remote REPOSITORY HEAD 'refs/tags/*'`.
Check the module sums against the public checksum database and the full commit
against the source repository. Resolve again before implementation and before
completion. Prefer a reviewed stable release if one appears. Validate required
updates in separate focused commits; do not move the reference pins here.

## Buffered distribution recovery candidate (2026-12-17)

[Fork PR 2](https://github.com/veryshyjelly/whatsmeow/pull/2) adds standalone
classification and offline recovery through the existing SDK protocol processor.
Review commit `86d984bc2253c3604395bb38356e1e43460ebbbc` before rollout.
The journal still owns exclusive access, the transaction and marker completion.
No upstream version or module path change. Resolved Go sums:

```
github.com/veryshyjelly/whatsmeow v0.0.0-20261217163636-86d984bc2253 h1:7xc3/kvTeKslenMTuz+58YmInn2zBCguDCtgMLv4KUM=
github.com/veryshyjelly/whatsmeow v0.0.0-20261217163636-86d984bc2253/go.mod h1:UKPKm+xfnWFYwiLWl+P23/D7gJhTdhmu4JxN21nV9vA=
```

## Group text with SDK setup (2026-12-17)

Fork commit `4a97770cf9559783b6b4c2b9afe23eae8367cd60` adds a separate
text projection and offline completion against an exact existing session.
The SDK owns signing-key and chain comparison and message-secret persistence.
No change to the upstream base, Signal dependency or standalone setup policy.

```
github.com/veryshyjelly/whatsmeow v0.0.0-20261217181511-4a97770cf955 h1:UOJIjyTfG5vudpySidCWFyBgJ59PCnPo0wjn/QMA0go=
github.com/veryshyjelly/whatsmeow v0.0.0-20261217181511-4a97770cf955/go.mod h1:UKPKm+xfnWFYwiLWl+P23/D7gJhTdhmu4JxN21nV9vA=
```

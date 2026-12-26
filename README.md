# Bifrost

Bifrost is a self-hosted WhatsApp–Telegram bridge written in Go. It routes
WhatsApp conversations into Telegram topics, contact bots or mirror groups,
and sends replies and edits back to the original conversation.

[Docker Hub](https://hub.docker.com/r/veryshyjelly/bifrost) · [Runtime guide](docs/RUNTIME.md) · [CLI](cmd/bifrost/README.md) · [Owner commands](docs/OWNER-COMMANDS.md)

## Choose a deployment path

| Starting point | What to use |
| --- | --- |
| New installation | [Docker Compose](#docker-compose) or the [standalone Helm chart](#kubernetes). Both provision the OpenWA gateway path (`run`). |
| Existing, activated bridge moving to WhatsMeow | Follow the [retained-account transition](docs/RUNTIME.md#retained-account-native-transition-manual-promotion-only) before using `run-native`. |
| Inspecting a configured installation | `serve` provides passive diagnostics. It does not dispatch messages. |

**Run only one active bridge per WhatsApp account.** Never start `run` and
`run-native` together. Even separate clusters cannot coordinate ownership if
they use different copies of the database.

## What the bridge does

- Relays text, photos, videos, voice messages, documents and static or animated stickers.
- Supports replies, [mentions](docs/IDENTITY-MENTIONS.md), edits, reactions,
  [polls](docs/POLL-CONTROLS.md) and scoped deletion controls.
- Archives [Status posts](docs/STATUS-ARCHIVE.md) and schedules [metadata refreshes](docs/METADATA-RUNS.md).
- Records delivery plans, message mappings and receipts in PostgreSQL. If a
  send might have succeeded, Bifrost keeps it for review rather than resending blindly.
- Reuses verified sticker conversions. [Local media cleanup](docs/HISTORY-ATTACHMENTS.md)
  can remove ordinary delivered copies after 24 hours, but preserves files
  still needed for retries or review.

## Native WhatsApp runtime

`run-native` connects directly to WhatsApp through the pinned
[WhatsMeow fork](https://github.com/veryshyjelly/whatsmeow). It uses the local
Telegram Bot API server, a PostgreSQL bridge database and a separate device
store. It does not need OpenWA, Redis or a WhatsApp browser session. Chromium
is still included for animated sticker conversion.

Native operation requires an existing activated account, its original identity
and keys, and a verified linked device. `pair-native` is an operator command,
not an empty-database installer. With writers stopped, `check-native` verifies
the saved checkpoint offline and `inspect-native` inspects the inbox. The
`compose.native*.yaml` files are for isolated testing, not production overrides.
**New history fetches are not available in native mode.** Recovery of missed
Status posts is best effort.

### Public bridge image

The [Docker Hub image](https://hub.docker.com/r/veryshyjelly/bifrost) is for
**Linux ARM64**. It contains the bridge and media tools, not PostgreSQL, the
Telegram Bot API server, a paired session or credentials. Its default command
is `serve`, not an active relay.

```sh
# Inspect the published image without starting a container.
docker buildx imagetools inspect docker.io/veryshyjelly/bifrost:latest
```

A checked push to `main` publishes `git-<full-commit>` and updates `latest`.
For deployment, pin `docker.io/veryshyjelly/bifrost@sha256:<digest>` from the
successful [CI run](https://github.com/veryshyjelly/bifrost/actions/workflows/ci.yml)
for that revision. `cache-arm64` is a BuildKit cache, not a runnable image.
See [image verification](docs/RUNTIME.md#public-arm64-bridge-builds).

### Check delivery health

Use the owner's `/status` command or authenticated `GET /v1/status`. A ready
pod alone does not tell you whether WhatsApp messages are moving.

| Field | Meaning |
| --- | --- |
| `nativeInboxBlocked` | The reader is waiting for SDK completion. Later WhatsApp intake may be delayed. |
| `nativeInboxIsolated` | Number of packets set aside by this reader. Later messages can still proceed, even in the same chat. |

Neither field proves connectivity. Isolated packets do not require a restart
or a manual skip. See the [native inbox guide](docs/RUNTIME.md#inspect-the-encrypted-native-inbox)
before investigating retained entries.

## Standalone installation with OpenWA

### Kubernetes

The [Helm chart](deploy/helm/bifrost) supports a single-node cluster, including
OrbStack. It starts in `storage` mode with PostgreSQL and retained claims. For a
new account use `providers` then `serve`. For a restore start `buffer` before
`verify` to receive authenticated events while checking the saved providers.
In this chart, only `run` dispatches queued work.
Credentials live in an existing Kubernetes Secret, never in Helm values.

Follow the [installation and transfer guide](docs/KUBERNETES.md) for image
builds, private dashboard access, activation and safe transfers.

### Docker Compose

Install Docker with Compose, then run:

```sh
make configure
# Fill TELEGRAM_API_ID and TELEGRAM_API_HASH in the private .go.env file.
make up
```

Obtain Telegram API credentials from [my.telegram.org](https://my.telegram.org).
`make configure` creates `.go.env` with owner-only permissions, independent database
credentials, encryption and webhook secrets, and a permanent account ID. Repeating
it preserves the existing file. Keep that identity and its keys with every backup.

The stack contains PostgreSQL, Redis, OpenWA, Telegram API and Bifrost. PostgreSQL
uses separate databases and application roles for the bridge and gateway. OpenWA's
browser/authentication configuration also requires its persistent `/app/data`
directory. Redis keeps its queue in append-only persistence.

| Endpoint | Compose default |
| --- | --- |
| OpenWA dashboard | `http://127.0.0.1:2786` |
| Bridge readiness | `http://127.0.0.1:3211/readyz` |
| PostgreSQL | `127.0.0.1:5433` |

Host listeners bind loopback. Applications inside Compose use their service names
and internal ports. Database initialization runs only for an empty volume;
changing an environment password does not rotate existing database credentials.

For a new installation, retrieve the dashboard bootstrap key locally:

```sh
docker compose -p bifrost-go --env-file .go.env exec openwa cat /app/data/.api-key
```

Pair WhatsApp in the dashboard and create a scoped API key. Fill the session/key
and Telegram owner, master bot and management destination fields in `.go.env`.
Set `BIFROST_COMMAND=run` and `BRIDGE_INGRESS_ENABLED=true`, then run `make up`
again. The initial `serve` mode provides passive diagnostics while configuring
providers. Explicit `run` starts the relay, scheduler and cleanup workflows.

OpenWA builds the [maintained fork](https://github.com/veryshyjelly/OpenWA) at a
reviewed full commit pin, retaining its media and mention fixes. Set
`OPENWA_SOURCE=../OpenWa` only when deliberately building a sibling checkout.

Use `make logs` to follow the bridge and gateway. `make down` retains volumes.
Keep paired engines stopped on any retired host; separate database copies cannot
coordinate runtime ownership with each other.

## Development

Use the Go version specified in [go.mod](go.mod). The project uses
pgx/v5, explicit SQL/sqlc and embedded Goose migrations. Provider clients, codec
dependencies and tools are pinned.

For dependency maintenance, start on a clean branch:

```sh
make deps-outdated  # Preview direct Go module and tool updates (no edits)
make update-deps    # Apply stable updates, tidy and verify the module graph
make deps-check     # Check for drift and verify checksums without updating
```

These commands discover modules and tools from Go, not a second version list.
`update-deps` resolves releases again at execution time. It holds untagged
and prerelease direct pins. The native runtime uses the reviewed WhatsMeow
replacement in `go.mod`; see the [SDK upgrade checks](docs/RUNTIME.md#native-protocol-boundary). Review the `go.mod` and `go.sum` diff, including
indirect changes. For one module use `go get MODULE@VERSION` then `go mod tidy`.
Use `go list -m -u all` to inspect indirect modules too. New major module paths,
[provider exceptions and gateway patches](docs/PROVIDER-CHECKS.md), server images,
Go toolchain, codecs and CI action pins require separate review. No deployment
is performed. Run the applicable checks before merging:

```sh
make check
make helm-check
make spec-check
make generate-check  # Check SQL bindings without rewriting them
```

`make check` runs formatting, vet, race-enabled Go tests, the private-file audit,
Compose validation and generated-query drift checks. Database integration tests
need an isolated PostgreSQL instance and create/drop unique test schemas:

```sh
BIFROST_TEST_DATABASE_URL='postgres://test_user:TEST_PASSWORD@localhost:5433/test_db?sslmode=disable' go test -race ./internal/postgres
```

Never point tests at the live database. Without that variable, database integration
tests skip explicitly. Codec tests additionally require
`BIFROST_TEST_CODECS=1`, the pinned Pillow/ffmpeg environment and Chromium; see
[sticker behavior and limits](docs/STICKER-LIMITS.md).

Read the [behavior contract](openspec/README.md), [runtime lifecycle](docs/RUNTIME.md),
[CLI commands](cmd/bifrost/README.md), [identity and mentions](docs/IDENTITY-MENTIONS.md),
[history and attachments](docs/HISTORY-ATTACHMENTS.md) and
[recovery controls](docs/TOPIC-RECONCILIATION.md). Private environments, databases,
media, credentials and backups do not belong in Git.

For full-history privacy checks and repository publication, see
[public repository checks](docs/PUBLISHING.md).

## License

Bifrost is available under the [MIT License](LICENSE). Bundled third-party code
retains its accompanying license notices.

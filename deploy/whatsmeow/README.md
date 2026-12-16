# Native staging

## Offline and diagnostic preflight

The preflight profiles cannot relay messages, pair or register callbacks. No production
promotion, Telegram service, OpenWA, Redis or reuse of legacy state. Use a
fresh test identity and isolated test PostgreSQL only. The preflight image
is not the production image. A successful schema check or diagnostic health
probe is **not** native session readiness.

## Disposable Compose project

Create a private `.native.env` (0600, ignored) with independently generated
random hex values (32 bytes each) for `NATIVE_ADMIN_PASSWORD`,
`NATIVE_BRIDGE_PASSWORD`, `NATIVE_DEVICE_PASSWORD`, `NATIVE_ENCRYPTION_KEY`,
`NATIVE_ADMIN_TOKEN` and `NATIVE_ACCOUNT_ID`. Keep the file and volume paired.
Use this standalone file, never overlay the default project. No published
ports; disposable credentials only on its internal Docker network. From root:

```sh
native() { docker compose -p bifrost-native-lab -f compose.native.yaml --env-file .native.env "$@"; }
native build device
native up -d --wait postgres
native run --rm migrate
native run --rm device init
native run --rm device check
native run --rm device inbox-init
native run --rm device inbox-check
native up -d --wait diagnostic
native down
```

Check each result before proceeding. Initial SQL runs only on a fresh volume;
`init` explicitly bootstraps the empty SDK schema. `check` accepts an SDK-only
store. `inbox-init` adds the encrypted inbox and pending-sync tables;
`inbox-check` requires both without creating them. `serve` initializes the
test bridge identity. Do not retry interrupted provisioning blindly or delete
volumes. The dedicated `native-store` tool cannot open a WhatsApp connection.

## Standalone Helm preflight

Build `deploy/whatsmeow/Dockerfile` with repository root as context. Use the
reviewed immutable `repository@sha256:…` as `image` in a private values file.
In a dedicated **test namespace**, provision an external isolated PostgreSQL
cluster per the device-storage guide with a separate prepared `bifrost` database
(no PUBLIC connect). Require verified TLS and a trusted CA. Use different existing
Secret names in `deviceSecret` (`BIFROST_DEVICE_DATABASE_URL`) and `bridgeSecret`
(`DATABASE_URL`, `BRIDGE_ENCRYPTION_KEY`, `BRIDGE_ADMIN_TOKEN`, `BIFROST_ACCOUNT_ID`).
Do not supply credential values to Helm. The chart has no Service or ingress.

```sh
helm upgrade --install candidate deploy/helm/native-preflight -n bifrost-lab \
  -f "$PRIVATE_VALUES" --set phase=offline --wait --wait-for-jobs
```

`offline` renders nothing. Change the phase one step at a time to `migrate`,
`init`, `check`, `inbox-init`, `inbox-check`, `diagnostic`, then `offline`. Wait for and inspect each
result **before** replacing the previous phase. A failed Job has no automatic
retry. Do not change an existing Job's immutable template; after review go
through `offline` before running it again. Diagnostic health is loopback-only;
no provider is selected and no native session is created.

## Optional checkpoint check (already paired lab only)

Skip this on fresh installs. Stop the lab listener and any other writers; use
only the matching test bridge and device databases. After `inbox-check`, run
one of the following:

- Compose: set `NATIVE_EXPECTED_PHONE` in the private env file and use
  `native run --rm paired-check` with the lab PostgreSQL running.
- Helm: add `BIFROST_EXPECTED_PHONE` to the existing bridge Secret, select
  `phase=paired-check`, inspect the Job result, then return to `offline`.

Supply the independently known phone number with country code, digits only.
Do not put it in Helm values or command arguments. Only this check needs both
DB credentials, the account, encryption key and phone; it gets no admin token.
It acquires ownership and checks the saved device against the bridge checkpoint
without connecting to WhatsApp. Failure is not permission to re-pair or reset
state: check ownership, schema and identity first. Success does not establish
that the WhatsApp server still accepts the session.

## Linux container rehearsal

The separate `Native bridge rehearsal` GitHub workflow builds the preflight
image on a disposable runner. It uses generated test credentials and the
internal-only Compose network, migrates a new bridge, initializes and checks
the device and inbox, and waits for the passive diagnostic health check. It
then stops diagnostics and mounts the compiled two-way worker test read-only
into a one-off container with only the test bridge database credential. A
skipped test fails the workflow. The test uses loopback provider fixtures, not
a paired WhatsApp device or live Telegram credentials. It publishes no image,
uses no Cantor secrets and does not modify the pinned production workflow.

## Separate active secondary lab (not the preflight image)

**This profile can send real messages, migrate the test bot to a local API,
register callbacks and drain pending jobs.** Use only with independent lab
credentials, explicit authorization and a reviewed queue. Never point it at
production, a primary bot, or a captured observation database without reviewing
its pending work. `secondary-lab` is a required session label, not proof that
credentials are safe. Stop the listener and diagnostics first. Verify the
existing lab stores with `paired-check`. No pairing, reset or migration runs
on worker startup. Do not retry a blocked handoff by deleting evidence.

Build from the repository root with `docker build -f deploy/whatsmeow/Dockerfile.lab
--build-arg CODEC_IMAGE="$REVIEWED_BIFROST_DIGEST" -t "$LAB_TAG" .` (one line).
Use a reviewed, matching Bifrost runtime image by immutable digest as the base
for its codec tools. Keep lab images separate from production. Publish only to
a private test repository and use the resulting immutable digest for deployment.
The normal and preflight binaries refuse `run-native-lab`.

### Compose

Use the same isolated project and private env file as preflight. Add
`NATIVE_WORKER_IMAGE` and `NATIVE_TELEGRAM_IMAGE` (reviewed digests),
`NATIVE_TELEGRAM_API_ID`, `NATIVE_TELEGRAM_API_HASH`, `NATIVE_TELEGRAM_MASTER_TOKEN`,
`NATIVE_TELEGRAM_OWNER_ID`, `NATIVE_TELEGRAM_MANAGEMENT_CHAT_ID`, the verified
`NATIVE_EXPECTED_PHONE` and `NATIVE_LAB_DISPATCH=secondary-only`. Only after
approval, use this explicit overlay with the lab project:

```sh
active() {
  docker compose -p bifrost-native-lab --env-file .native.env \
    -f compose.native.yaml -f compose.native-lab.yaml --profile secondary "$@"
}
active up -d --wait postgres telegram-api
active up -d worker
```

Check `/readyz` from inside the private network; health alone is not readiness.
Stop `worker` before `telegram-api` and leave volumes intact. Only worker and
Telegram join the egress network. No host ports, gateway or Redis are needed.

### Helm

Use `deploy/helm/native-lab` in a dedicated lab namespace, never together
with another writer. `phase=offline` renders nothing. Provide `image` by digest,
`bridgeSecret` and `deviceSecret` as for paired-check, plus `telegramSecret`
with `TELEGRAM_MASTER_TOKEN`, `TELEGRAM_OWNER_ID`, `TELEGRAM_MANAGEMENT_CHAT_ID`.
Set `telegramService` to the isolated local Telegram API Service on port 8081,
`telegramClaim` to its archive PVC (mounted read-only) and `mediaClaim` to a
separate persistent volume writable by UID 1000. Provision mounts and directory
permissions first. Allow the lab Telegram API to reach the worker Service on
3210 and restrict network access to lab peers and required provider endpoints.
Do not expose the admin or callback port publicly. Only explicit `phase=secondary-only`
renders the one-replica Recreate deployment and internal Service. Use offline
and await termination before maintenance or switching lab environments.

The tagged worker starts without a history source: new history fetches fail
without contacting the phone or posting local content. Status remains push-only.
Neither profile is production-qualified. CI verifies refusal on unpaired stores
and exercises the worker with synthetic endpoints, not a real dispatch session.

### ARM64 lab build on GitHub

`Secondary lab ARM64 image` runs for changes to its build definition or
by manual dispatch. Select a reviewed `main` revision for a one-day artifact.
The Bake graph uses the ordinary Dockerfile at the same commit as its local
codec base. The runner tests the tagged guard with networking disabled, and
checks the codec tools. Only `main` can upload the separate `secondary-lab-arm64-…`
artifact. The workflow cannot publish to Zot or change Kubernetes. Never
substitute this archive for the ordinary production candidate. Verify the run,
revision and `sha256sum -c native-lab.tar.sha256` before any lab-only import.
The archive checksum is not the image manifest digest used in Helm values.

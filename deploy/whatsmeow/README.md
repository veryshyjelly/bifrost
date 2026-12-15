# Native staging — offline and diagnostic only

These profiles cannot relay messages, pair or register callbacks. No production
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

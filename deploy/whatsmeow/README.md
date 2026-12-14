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
native up -d --wait diagnostic
native down
```

Check each result before proceeding. Initial SQL runs only on a fresh volume;
`init` explicitly bootstraps the empty SDK schema. `serve` initializes the
test bridge identity. Do not retry interrupted provisioning blindly or delete
volumes. The dedicated `native-store` tool cannot open a WhatsApp connection.

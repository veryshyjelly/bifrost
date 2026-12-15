# Native device storage — isolated setup (3.1)

This is a separate, unpaired test installation. It does not convert the
secondary lab database, copy a browser profile, start a client or enable a
provider in `cmd/bifrost`. Keep existing bridge, OpenWA and paired stores
untouched. The current SDK approval is for isolated use only.

## Disposable test

As a non-root user with local PostgreSQL binaries, run:

```sh
BIFROST_TEST_PG_BIN="$(pg_config --bindir)" make whatsmeow-store-check
```

The test starts its own short-lived cluster with only a private Unix socket.
It does not take a PostgreSQL administrator URL. It provisions the roles and
database, verifies denied cross-access in both directions, checks passive
startup, bootstraps an empty schema, preserves a synthetic row on re-run,
and refuses competing setup, role escalation, version and column drift.

## Separate test installation

1. Use a **fresh, private test PostgreSQL cluster**. Do not point this at
   Cantor, the paired `lifecycle` store or a populated application cluster.
   Use local socket authentication or verified TLS. As the cluster
   administrator, connected to its maintenance database, run:

   ```sh
   psql -X -v ON_ERROR_STOP=1 -d postgres -f deploy/whatsmeow/provision.sql
   ```

   This script is for first provisioning only. It stops on existing roles or
   databases; never drop a database or reset credentials to rerun it. An
   interrupted bootstrap requires review. The admin owns the database; the
   restricted role owns only the dedicated schema. In an interactive admin
   `psql` session use `\password bifrost_device`, then `ALTER ROLE
   bifrost_device LOGIN;`. Keep that password independent of all application
   roles. Prevent access to other applications even via PUBLIC grants.
2. Build `make whatsmeow-lab`. Supply only `BIFROST_DEVICE_DATABASE_URL`
   via a private environment, using the `bifrost_device` role and database
   on a single endpoint. Prefer a private socket with an explicit port and
   `sslmode=disable` for local tests or `sslmode=verify-full` with a trusted
   root for TCP. Never pass credentials as CLI arguments. The lab does not
   use `DATABASE_URL` for these commands.
3. Run `bin/whatsmeow-lab store-init` **explicitly**, then
   `bin/whatsmeow-lab store-check`. Both should print `verified`. The latter
   uses read-only transactions. Neither reads device rows or pairs a client.
   A later `store-init` on an existing schema only checks it; no implicit
   upgrades, repair or resets. On failure preserve the database for review.

## Boundaries

The setup lock serializes these two commands, not bridge ownership. The
[store implementation](../../../internal/providers/whatsmeow/devicestore/store.go)
requires the reviewed fresh SDK schema (version 16, compatibility 8) and a
fingerprint of ordinary table and column names, types and nullability in the
restricted schema. This is not a full constraint/index audit. When reviewing
an SDK update, inspect its schema changes and migration path before updating
these checks; a version mismatch never authorizes automatic migration.

Device state includes sensitive keys. A restricted role is **not encryption**.
Encrypted restore, generation fencing, runtime ownership and approval for
storing real device material are still required before any live use.

## Session ownership (3.2, isolated implementation)

[WithSession](../../../internal/providers/whatsmeow/devicestore/session.go)
acquires the existing bridge runtime lease against the retained account before
opening the restricted device store. It requires exactly one saved device and
an independently supplied fingerprint of its full JID, identity public key and
noise public key. Never compute the expected pin from the candidate store at
startup. The two databases remain distinct; no cross-database transaction is
assumed. The device connection cannot be replaced within a session, even if
`database/sql` attempts to reconnect after losing its advisory lock.

The callback must honor cancellation, check ownership at operation boundaries
and drain its handlers before returning. The watchdog checks both connections.
On normal shutdown the callback returns before the device store and finally
the account lease are released. A retired session stays invalid. The isolated
cluster test interrupts each lock backend independently and verifies refusal
of a competing owner, wrong account, missing device and changed key.

Opening an owned session does not connect a socket, pair a new device or
implement automatic reconnect. Generation-bound admission and receipt
writes still require independent fencing; a periodic ping is not an atomic
write guard. No production path calls this implementation.

## First pairing and checkpoint (3.2)

The [explicit pairing adapter](../../../internal/providers/whatsmeow/devicestore/pair.go)
requires an unbound bridge account, an initialized but empty device store,
an independent phone JID (not a LID or device address) and a private QR
presentation callback. The SDK pre-pair callback checks the phone and ownership
before accepting a link. QR strings and raw pairing errors must not enter logs.
Pairing expires after three minutes. No automatic reconnect or dispatch.

Only after SDK success and a matching database reload may the existing account
lease insert the fingerprint into `native_device_bindings` (additive Goose
migration 46). The device store retains the credentials. The bridge checkpoint
contains no phone number, QR material or private keys. Subsequent sessions
require the stored pin, expected pin and reloaded device to agree. No upsert,
implicit adoption, logout, key replacement or reset is provided.

The writes are not atomic across databases. After interruption, preserve both
stores. A device without a binding or binding without its device blocks normal
startup and fresh pairing. Do not retry ambiguous pairing automatically.
The isolated test uses a synthetic link callback and real PostgreSQL writes;
it does not verify a live QR exchange. There is no operator pairing command or
production selector yet. Private QR presentation, trusted phone configuration,
SDK lifecycle drain and explicit recovery remain required before live use.

## Fresh-client reconnect supervisor (3.2)

[Run](../../../internal/providers/whatsmeow/devicestore/reconnect.go) holds both
ownership leases across reconnects. Before each attempt it checks the saved
account fingerprint and reloads exactly one matching SDK device. A transient
network failure or disconnect retires the connection. The callback must return
and drain work before the supervisor disconnects the old client and constructs
a new one. The previous connection context stays canceled even if the account
lease is still valid. Backoff starts at one second and caps at 30 seconds.
Only connection attempts are retried; no application send is replayed here.

Logout, replacement, unexpected pairing and SDK permanent disconnect events
stop the supervisor. Caller cancellation stops dial, active work or backoff.
The callback may deliberately return to stop. A fresh callback starts only
following a connected event and successful identity, ownership and socket
checks. The connection-scoped check is not an atomic database write fence.

Virtual-time tests exercise these decisions with simulated clients. This is
not yet wired to `run`, pairing UI, ingress or send effects. Do not start it
against live traffic: a working network session without durable admission is
not a bridge. Actual reconnect, SDK-internal draining and generation-fenced
admission still require verification before activation.

When the bridge already has a verified self phone, first pairing also requires
an exact match to that account-scoped record under both leases, before QR
presentation. Missing evidence is allowed on a new installation; a read error
or conflict is not. Pairing never updates the retained self record.

### Manual secondary pairing (isolated lab only)

After separate authorization, use a private unrecorded local terminal, a
trusted `qrencode` on PATH and `make whatsmeow-lab`. Stop existing writers.
Provide `DATABASE_URL`, `BIFROST_ACCOUNT_ID`, `BRIDGE_ENCRYPTION_KEY` for the
already migrated and initialized **test** bridge, `BIFROST_DEVICE_DATABASE_URL`
for its empty prepared store and `BIFROST_EXPECTED_PHONE` (international digits
without `+`) via a private environment. Run `bin/whatsmeow-lab pair-secondary`.
Confirm `PAIR SECONDARY` on the controlling terminal. Scan only with that
secondary account. Do not use a logged remote terminal or a container console.
No CLI secrets, QR files or automatic retry. A failed or interrupted link needs
inspection of both stores and the phone's linked devices, not a reset. This
command does not start the worker or authorize a live test.

### Optional durable envelope storage

Run `bin/whatsmeow-lab store-inbox` with only the restricted device DSN
(`BIFROST_DEVICE_DATABASE_URL`) after `store-init`, offline and under the
same exclusive device lock. This creates the separate `bifrost_inbox` table
transactionally; it never upgrades the SDK layout. Check and init remain
compatible with unextended v16 stores, check the extension if present and
refuse incompatible layouts. No automatic repair, downgrade or credential
reset. This operation is not pairing or a connection test.

### Verify and rehearse a paired secondary inbox

Use only the dedicated secondary databases above, after `store-inbox` and
`pair-secondary`, with the same private settings including expected phone.
Do not supply Telegram or gateway credentials. No other listener, gateway or
worker may use this identity. The legacy socket-only observer is not a paired
bridge checkpoint and cannot substitute for this setup.

1. `bin/whatsmeow-lab check-secondary` checks the bridge key, saved device
   fingerprint, independent phone, restricted device schema and encrypted
   inbox setup offline. It does not prove network login or drain messages.
2. Only with separate authorization for secondary account ingestion, run
   `bin/whatsmeow-lab listen-secondary` in a private terminal and type
   `LISTEN SECONDARY INBOX`. The listener connects for up to 15 minutes.
   It may acknowledge WhatsApp traffic, persist encrypted input and create
   real bridge jobs in the test database under `secondary-lab`. No worker,
   Telegram registration, application sends or history requests are started.
3. Stop with Ctrl-C. `observed` indicates at least one authenticated generation,
   not successful delivery. If blocked, preserve both databases and inspect
   the unsupported envelope before retrying. Do not clear the queue, reset
   pairing or attach these databases to a production runtime.

Run the lab and provider PostgreSQL fixtures serially (`go test -p 1 -race
./internal/providers/whatsmeow/... ./internal/providers/whatsmeow/testdata/lab`)
when using one disposable PostgreSQL database.

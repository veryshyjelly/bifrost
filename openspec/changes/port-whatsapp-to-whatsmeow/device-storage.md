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

This does not connect a socket, create a device, persist an account binding,
or implement automatic reconnect. Generation-bound admission and receipt
writes still require independent fencing; a periodic ping is not an atomic
write guard. No production path calls this implementation.

# Port WhatsApp to whatsmeow with explicit recovery limits

## Why

The current Go bridge talks to OpenWA, which keeps WhatsApp Web running in
Chromium. A native client could remove the continuously running browser, its
startup dependency and a separate delivery hop. Lower memory use is a goal to
measure, not a reason to accept lost messages or fewer features.

## What Changes

- Add `go.mau.fi/whatsmeow` as an **opt-in** WhatsApp provider in the existing
  Go process. Keep the maintained OpenWA fork and SDK as the default and the
  reference implementation. Keep `github.com/go-telegram/bot` unchanged.
- Move provider translation behind the existing workflow boundaries. Reuse
  authenticated Telegram ingress, ownership, ordered jobs, frozen plans,
  receipts, mappings, media cleanup, owner controls and recovery.
- Prove device persistence, durable event admission and safe sends first.
  Explicitly test deep history, missed Status posts, expired media, poll
  secrets and actions on pre-port messages before proposing a cutover.
- Keep native `/history` phone-only and on demand. If a complete response
  cannot be verified, use the existing failed-fetch path, never a local archive.
- Owner-approved exception: allow best-effort recovery of missed Status posts
  on whatsmeow only. Preserve live posts, reconnect replay, mutes, expiry and
  passive operation. Disclose unavailable listing coverage on `/statuses`.
- Offer a native deployment path without starting OpenWA or its Redis instance.
  Preserve the existing Compose stack, provider state and fallback procedure.
  Animated sticker conversion may still launch a short-lived renderer.

## Scope and decisions

This is a **proposal**, not authorization to pair a device, change production,
remove a provider or relax any user-visible requirement. The [current specs](../../specs/)
and accepted changes remain the baseline. Only the proposed integration deltas
permit an alternate transport; the current OpenWA requirements remain in force
until reviewed. Apart from the explicit native Status exception above, missing parity blocks rollout. Any intentional change to behavior
requires a separate owner decision and OpenSpec change, not a hidden fallback.

Review separately: an exact dependency revision if no stable release exists,
any required upstream fix, storage and retention of sensitive native evidence,
and the production cutover. Changing the default or retiring OpenWA/Redis is
**not** part of this change.

## Impact

The work spans `cmd/bifrost`, provider-facing workflow types, PostgreSQL,
configuration, diagnostics, Compose and standalone Helm. Production chart,
credentials, release checks and monitoring changes belong in a separate reviewed
infrastructure PR. No runtime, dependency, database or deployment changes are
made by this planning PR. See [design and evidence](design.md) and the
[focused commit sequence](tasks.md).

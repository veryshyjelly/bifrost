## Why

A WhatsApp server acknowledgement is not evidence the recipient could read a
message. The native client currently declines every device retry receipt,
even for a private message the server acknowledged and the worker committed.
That can leave a phone showing “Waiting for this message”. There is no
historical record of which phones asked for retries.

## What Changes

- Let the active native worker authorize the SDK's same-ID, single-device
  response to a genuine private retry receipt. Keep a bounded, generation-local
  record of acknowledged relay packets, not a second message store.
- Require both a matching cached packet and the account's confirmed, unchanged
  send. Limit increasing retry counts per device. Reject ambiguous writes,
  unrelated destinations, mutations, stale clients and release pauses.
- Keep diagnostics, missing-cache behavior, reconnect fencing and all ordinary
  delivery and recovery paths unchanged. No replay on rollout or restart.
- Log authorization with only the retry count, never addresses or content.

## Impact

Native adapter, read-only PostgreSQL verification, runtime composition and
isolated tests. No new SDK, schema, media retention or change to session keys.
WhatsMeow owns the wire response. Authorization is not recipient confirmation.

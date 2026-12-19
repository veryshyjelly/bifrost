## Why
A multicast group video stopped native startup and unsupported chat items held later messages indefinitely.

## What Changes
Replace conversation holds with transactional ignore for verified unsupported chat content, including multicast application messages. Leave SDK, lease, identity, ambiguous content and storage failures blocking. Previously held rows are reclassified on replay.

## Impact
Native ingress, offline inspection and device-store tests. Ignored payloads are not recoverable after marker commit. No migration or new media retention.

## Why
A parser refusal at the encrypted inbox head can terminate a healthy connection and cancel the whole dispatch runtime, then repeat at startup. Parser, SDK and persistence operations currently share error values.

## What Changes
Separate local classification from SDK/storage execution. Unsupported verified application content still receives a marker-only commit. Isolate local parser rejections after SDK completion without blocking subsequent admissions. Report isolation separately from SDK waits. Preserve terminal ownership, identity, protocol evidence, storage and SDK failure behavior. Do not invent a relay job for a mutation confirmed to have no original message.

## Impact
Native receiver, device inbox runtime, authenticated status and native target lookup. No additional payload copy or automatic recovery of uncertain sends.

Completed companion or context-bearing app-state shares require exact comparison with SDK-persisted records, never reconstruction. Normal worker completion drains the current handoff before joining the reader to preserve the owned PostgreSQL connection.

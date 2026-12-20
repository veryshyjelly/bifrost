## Why
A parser refusal at the encrypted inbox head can terminate a healthy connection and cancel the whole dispatch runtime, then repeat at startup. Parser, SDK and persistence operations currently share error values.

## What Changes
Separate local classification from SDK/storage execution. Unsupported verified application content still receives a marker-only commit. An unclassifiable local packet remains an ordered barrier, without cancelling independent work. Report the barrier in authenticated diagnostics and retry at a bounded cadence. Preserve terminal ownership, identity, protocol evidence, storage and SDK failure behavior. Do not invent a relay job for a mutation confirmed to have no original message.

## Impact
Native receiver, device inbox runtime, authenticated status and native target lookup. No new persistent payload, bypass of the head, or automatic recovery of uncertain sends.

## Why

A redelivered WhatsApp stanza can arrive with a different envelope timestamp. Comparing that timestamp as content misclassifies an already admitted message as a sender conflict and prevents startup replay from advancing.

## What Changes

- Compare a native chat redelivery against the original admitted source using its original timestamp. Require positive times and keep the stored time, session, identity, payload and receipts intact.
- Keep media retrieval evidence bound to the first source time. Report remaining identity conflicts as a fixed category without raw errors.
- Test durable replay and same-chat progress without relaxing conflicting content, alias, SDK or delivery checks.

## Impact

Native chat source reconciliation only; no schema, key, provider, history, edit or Status changes.

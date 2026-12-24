## Why

The linked device does not necessarily receive an echo of its own send. The bridge stored a confirmed Telegram-to-WhatsApp mapping, then required an inbox key learned only from an echo to edit it. Replies and other interactions can hit the same gap.

## What Changes

- Treat the scoped, confirmed native send as original target evidence, without waiting for a second message. Verify the actual selected effect, account, device, sender and original session-derived stanza, including for existing sends.
- Preserve separate edit ACKs and original receipts. Return a scoped notice on unsupported edits and definite provider refusals. Never replace content with another send.
- Exercise real provider builders through the native worker with no synthetic echo, including duplicate webhooks and restart.

## Impact

Native target resolution, relay persistence and edit refusal handling. No migration, historical receipt rewrite, automatic replay, additional media retention or change to provider protocols.

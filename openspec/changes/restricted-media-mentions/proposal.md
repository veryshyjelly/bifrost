## Why

A native bot mention can trigger Telegram `BOT_ACCESS_RESTRICTED` in a media caption. Treating that as a format error sends the same mention in a document and can block the rest of that conversation. Existing failed jobs may already have a discarded photo and a pending document.

## What Changes

- Recognize the specific Telegram send that definitively refused the frozen caption. Verify every tagged bot with the master in that destination before replacing only native bot mentions with public profile links.
- Keep the selected upload (including an already selected original document), any separate caption label and their receipts independent. Journal the linked request under its own key. Preserve ordinary media fallback for unrelated format refusals.
- Retain the existing text fallback, unknown-send review, frozen history batch and explicit retry requirements.

## Impact

Native Telegram packet delivery and its existing PostgreSQL plan journal only. No schema migration, route or bot settings change, automatic replay of failed jobs or deployment.

# Support native non-text quotes and unavailable contact metadata

## Why

A mapped WhatsApp image can lack a caption. Rejecting that quote blocks the Telegram stream. Missing device contacts and unsuccessful profile picture reads can also block unrelated metadata reports.

## What Changes

- Construct typed quotes from verified retained native source evidence without storing or downloading more media.
- Classify missing SDK contact records and unsuccessful profile-picture reads as explicit provider outcomes within the existing target budget. Preserve generation, ownership and uncertain-write fences.

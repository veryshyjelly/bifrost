## Why
A completed app-state key request from another device on the same account has no chat action. Retaining it at the head prevents subsequent WhatsApp delivery.

## What Changes
Recognize a standalone self-peer request only after the SDK marker clears. Never service requests, derive keys, or acknowledge a pending protocol operation. Align offline inspection and runtime.

## Impact
Native device inbox only. No schema or SDK change.

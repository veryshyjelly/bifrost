# Isolate Bifrost queue blockers

## Why

Owner-generated Telegram membership notifications have no relay action, but an unsupported result blocks subsequent jobs on their streams. A metadata seal waiting on failed targets also wins the paced worker repeatedly and starves unrelated cleanup.

## What Changes

- Complete standalone Telegram membership notifications as passive events after authentication and observation.
- Exclude metadata finalizers with unfinished dependencies from claims, retaining the transactional recheck. Do not log deliberate requeues as handler failures.
- Preserve existing failed jobs for explicit review. Do not reset or bypass any failures, delivery effects or run outcomes.

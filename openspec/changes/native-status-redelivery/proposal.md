## Why

A native Status can return with a different envelope time. The time is not part of the event key, but comparing the entire new payload against the original job rejects even a time-only difference as an identity conflict. The retained row then blocks startup and later traffic. The chat redelivery rule does not cover Status.

## What Changes

- For an existing native Status job only, compare a verified redelivery at the first admitted posting time, including any sealed media descriptor.
- Keep the first job, posting time, expiry, skip decisions and receipts. Reject invalid times and any other difference in the saved evidence.

## Impact

Native Status admission only. No changes to keys, schema, providers, chat or mutation matching, archive policy or production deployment. Deployment requires separate review.

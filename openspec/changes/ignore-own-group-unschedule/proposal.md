## Why
A cancellation of an unsent scheduled group message has no relay target and can stall native intake.

## What Changes
Ignore only an exact standalone own group cancellation after validating its source. Preserve edit, revoke and peer handling.

## Impact
Native application classification and offline preview. No schema change.

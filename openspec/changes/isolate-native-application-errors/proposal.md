## Why
An unsupported group reaction stopped startup. Failure isolation depended on the parser branch rather than the source and stage.

## What Changes
Use one pre-storage policy for application content and mutations. Discard only verified single-application parser rejections. Preserve protocol and identity boundaries.

## Impact
Native ingress and inspection. No schema change or new storage.

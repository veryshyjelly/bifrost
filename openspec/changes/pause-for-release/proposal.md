# Quiesce the active worker for a reviewed image replacement

## Why
A status snapshot cannot prevent a new send starting between inspection and SIGTERM.

## What Changes
Allow an authenticated local operator to request a short, non-persistent pause
between jobs. Ingress, ownership checks and receipt semantics stay unchanged.

## Capabilities
### Modified Capabilities
- `go-runtime-integration`: a bounded, authenticated release pause in explicit run.

## Impact
Only the dispatch runtime and its local admin HTTP interface. No new schema,
secret, automatic image selection, cloud credentials or deployment authority.

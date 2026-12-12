# Release pause
Use an unbuffered rendezvous with the existing single paced worker. Only its
next Claim can receive the request; a count of running jobs is not a fence.
The worker checks the in-memory deadline before pacing and maintenance, returning
ErrNoJob without touching the store. A lost acknowledgement costs at most one
pause; concurrent requests cannot extend it. The operator must use a short
request timeout and start replacement immediately, not treat this as a durable
lock. The runtime ownership lease and shutdown paths remain authoritative.

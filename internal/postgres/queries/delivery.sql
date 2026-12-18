-- name: LockIdentity :exec
SELECT pg_advisory_xact_lock(725104321);

-- name: Identity :one
SELECT account_id, key_fingerprint FROM bridge_identity WHERE singleton = true;

-- name: CreateIdentity :exec
INSERT INTO bridge_identity (account_id, key_fingerprint) VALUES ($1, $2);

-- name: Enqueue :one
WITH gate AS (
  SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(account_id)::text || ':' || sqlc.arg(stream)::text, 0))
)
INSERT INTO jobs (account_id, dedup, stream, kind, payload)
SELECT sqlc.arg(account_id), sqlc.arg(dedup), sqlc.arg(stream), sqlc.arg(kind), sqlc.arg(payload) FROM gate
WHERE NOT EXISTS(SELECT 1 FROM legacy_ingress_dedup old WHERE old.account_id=sqlc.arg(account_id) AND old.dedup=sqlc.arg(dedup))
ON CONFLICT (account_id, dedup) DO NOTHING
RETURNING id;

-- name: Claim :one
WITH candidate AS (
  SELECT j.id FROM jobs j
  WHERE j.state = 'pending' AND j.due <= clock_timestamp()
    AND (COALESCE(cardinality(sqlc.arg(kinds)::text[]),0)=0 OR j.kind=ANY(sqlc.arg(kinds)::text[]))
    AND NOT EXISTS (SELECT 1 FROM legacy_imports li WHERE li.account_id=j.account_id AND li.activated_at IS NULL)
    -- A seal cannot make progress until all dependencies have finished.
    -- SealMetadataRun still rechecks under the directory lock after claim.
    AND (j.kind <> 'sync-seal' OR (
      NOT EXISTS (
        SELECT 1 FROM metadata_run_targets t
        JOIN jobs target ON target.id=t.job_id
        WHERE t.account_id=j.account_id AND t.run_id=(j.payload->>'run')
          AND (t.outcome='queued' OR target.state<>'done')
      ) AND NOT EXISTS (
        SELECT 1 FROM metadata_run_requests r
        JOIN jobs request ON request.id=r.job_id
        WHERE r.account_id=j.account_id AND r.run_id=(j.payload->>'run')
          AND request.state<>'done'
      )
    ))
    AND NOT (j.kind='wa' AND EXISTS (
      SELECT 1 FROM history_runs h WHERE h.account_id=j.account_id AND h.state IN ('queued','fetching','delivering')
      AND h.whatsapp_chat=COALESCE((SELECT s.whatsapp_chat FROM whatsapp_sources s WHERE s.account_id=j.account_id AND s.job_id=j.id),
        CASE WHEN j.stream LIKE 'wa:%' THEN substring(j.stream FROM 4) ELSE '' END)
    ))
    AND NOT EXISTS (
      SELECT 1 FROM jobs p WHERE p.account_id = j.account_id AND p.stream = j.stream
        AND p.id <> j.id AND (p.id < j.id OR p.state = 'running') AND p.state <> 'done'
    )
  ORDER BY CASE
    WHEN j.kind = 'history' OR j.kind LIKE 'history-%' THEN 4
    -- Initial enqueue uses the same transaction timestamp for due and created.
    -- A rescheduled metadata target must not repeatedly displace due cleanup.
    WHEN j.kind = 'sync-target' AND j.due > j.created THEN 3
    WHEN j.kind LIKE 'control-%' THEN 2
    WHEN j.kind LIKE 'sync-%' OR j.kind LIKE 'status-%' THEN 1
    ELSE 0 END, j.id
  FOR UPDATE OF j SKIP LOCKED LIMIT 1
)
UPDATE jobs SET state = 'running', attempts = attempts + 1,
  claim_token = sqlc.arg(token), lease_until = clock_timestamp() + sqlc.arg(lease_seconds)::integer * interval '1 second'
FROM candidate WHERE jobs.id = candidate.id RETURNING jobs.*;

-- name: LockClaim :one
SELECT * FROM jobs WHERE id = $1 AND claim_token = $2 AND state = 'running'
  AND lease_until > clock_timestamp() FOR UPDATE;

-- name: Renew :execrows
UPDATE jobs SET lease_until = clock_timestamp() + sqlc.arg(lease_seconds)::integer * interval '1 second'
WHERE id = sqlc.arg(id) AND claim_token = sqlc.arg(claim_token) AND state = 'running' AND lease_until > clock_timestamp();

-- name: SetJobState :exec
UPDATE jobs SET state = sqlc.arg(state), claim_token = '', lease_until = NULL,
 due = clock_timestamp() + sqlc.arg(delay_seconds)::integer * interval '1 second' WHERE id = sqlc.arg(id);

-- name: UnfinishedEffects :one
SELECT count(*) FROM effects WHERE job_id = $1 AND state NOT IN ('done','discarded');

-- name: GetEffect :one
SELECT * FROM effects WHERE account_id = $1 AND effect_key = $2 FOR UPDATE;

-- name: CreateEffect :exec
INSERT INTO effects(account_id, effect_key, job_id, state, request)
VALUES ($1, $2, $3, 'pending', $4) ON CONFLICT DO NOTHING;

-- name: StartEffect :exec
UPDATE effects SET state = 'sending' WHERE account_id = $1 AND effect_key = $2 AND state = 'pending';

-- name: ResolveEffect :execrows
UPDATE effects SET state = sqlc.arg(state), result = sqlc.narg(result)
WHERE account_id = sqlc.arg(account_id) AND effect_key = sqlc.arg(effect_key)
  AND job_id = sqlc.arg(job_id) AND state = 'sending';

-- name: ExpiredJobs :many
SELECT * FROM jobs WHERE state = 'running' AND lease_until <= clock_timestamp()
ORDER BY id FOR UPDATE SKIP LOCKED;

-- name: MarkSendingUncertain :exec
UPDATE effects SET state = 'uncertain' WHERE job_id = $1 AND state = 'sending';

-- name: HasUncertainEffect :one
SELECT EXISTS(SELECT 1 FROM effects WHERE job_id = $1 AND state = 'uncertain');

-- name: ReviewJob :one
SELECT * FROM jobs WHERE id = $1 AND state IN ('failed', 'uncertain') FOR UPDATE;

-- name: ResetUncertainEffects :exec
UPDATE effects SET state = 'pending' WHERE job_id = $1 AND state = 'uncertain';

-- name: JobCounts :many
SELECT state, count(*) FROM jobs GROUP BY state ORDER BY state;

-- name: HasSendingEffect :one
SELECT EXISTS(SELECT 1 FROM effects WHERE job_id = $1 AND state = 'sending');

-- name: DiscardEffect :execrows
UPDATE effects SET state = 'discarded'
WHERE account_id = $1 AND effect_key = $2 AND job_id = $3 AND state = 'pending';

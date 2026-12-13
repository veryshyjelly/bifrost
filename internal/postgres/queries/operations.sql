-- name: OperationCounts :one
SELECT (SELECT count(*) FROM bridge_bots b WHERE b.account_id=sqlc.arg(account_id)::text)::bigint AS bots,
(SELECT count(*) FROM bridge_routes r WHERE r.account_id=sqlc.arg(account_id)::text)::bigint AS conversations,
(SELECT count(*) FROM telegram_observations o WHERE o.account_id=sqlc.arg(account_id)::text AND NOT o.deleted AND o.cleanup_error<>'')::bigint AS cleanup_problems;
-- name: OperationJobCounts :many
SELECT state,count(*)::bigint AS count FROM jobs WHERE account_id=$1 GROUP BY state ORDER BY state;
-- name: OperationLastSync :one
SELECT p.payload FROM metadata_reports p JOIN metadata_runs r ON r.account_id=p.account_id AND r.run_id=p.run_id
WHERE p.account_id=$1 AND r.state='completed' ORDER BY (p.payload->>'FinishedAt')::bigint DESC,p.job_id DESC LIMIT 1;
-- name: OperationNoticeSettings :one
SELECT payload FROM operation_notice_settings WHERE account_id=$1;
-- name: SaveOperationNoticeSettings :exec
INSERT INTO operation_notice_settings(account_id,payload) VALUES($1,$2)
ON CONFLICT(account_id) DO UPDATE SET payload=EXCLUDED.payload;

-- name: RetireUncertainNotices :execrows
-- SetJobState stamps due on entry to uncertainty, including lease recovery.
-- Lock the same job as ReviewJob; never reset the effect or complete its plan.
WITH eligible AS (
  SELECT j.id FROM jobs j
  JOIN control_plans p ON p.account_id=j.account_id AND p.job_id=j.id AND p.plan_key=j.dedup
  JOIN effects e ON e.account_id=j.account_id AND e.job_id=j.id AND e.effect_key=j.dedup||':text:0'
  WHERE j.account_id=sqlc.arg(account_id) AND j.state='uncertain'
    AND j.due <= now()-interval '168 hours' AND j.lease_until IS NULL AND j.claim_token=''
    AND ((j.kind='management' AND j.payload->>'type' IN ('delivery_problem','session_status')
          AND j.dedup='management:'||(j.payload->>'id') AND j.stream=j.dedup)
      OR (j.kind='control-sync-report' AND j.dedup='sync-finish:'||(j.payload->>'RunID')
          AND j.stream='metadata-notice:'||(j.payload->>'RunID') AND EXISTS (
            SELECT 1 FROM metadata_reports m JOIN metadata_runs r USING (account_id,run_id)
            WHERE m.account_id=j.account_id AND m.job_id=j.id AND m.run_id=j.payload->>'RunID'
              AND r.state='completed' AND r.session_id=j.payload->>'Session' AND r.source=j.payload->>'Source')))
    AND NOT EXISTS (SELECT 1 FROM jobs other WHERE other.account_id=j.account_id
                    AND other.stream=j.stream AND other.id<>j.id AND other.state<>'done')
    AND NOT EXISTS (SELECT 1 FROM relay_plans WHERE job_id=j.id)
    AND NOT EXISTS (SELECT 1 FROM effects x WHERE x.job_id=j.id AND (x.account_id,x.effect_key)<>(e.account_id,e.effect_key))
    -- Accept only a single plain notice. Unknown control intent fails closed.
    AND e.state='uncertain' AND NOT p.complete AND p.payload->>'Key'=j.dedup AND p.payload->>'Prefix'=''
    AND jsonb_strip_nulls(p.payload) - ARRAY['Key','Prefix','Target','Packets','ReplyTTLSeconds']::text[] = '{}'::jsonb
    AND p.payload->'Packets'=jsonb_build_array(e.request->'Packet')
    AND e.request=jsonb_build_object('Target',p.payload->'Target','Packet',p.payload#>'{Packets,0}')
    AND e.request#>>'{Target,BotID}'<>'' AND e.request#>>'{Target,ChatID}' NOT IN ('','0')
    AND coalesce(e.request#>'{Packet,Target}',e.request->'Target')=e.request->'Target'
    AND jsonb_typeof(e.request#>'{Packet,Text}')='string' AND e.request#>>'{Packet,Text}'<>''
    AND jsonb_strip_nulls(e.request->'Packet') - ARRAY['Text','Entities','Target']::text[] = '{}'::jsonb
  ORDER BY j.due,j.id LIMIT 128 FOR UPDATE OF j SKIP LOCKED
)
UPDATE jobs SET state='done',due=clock_timestamp() FROM eligible WHERE jobs.id=eligible.id;

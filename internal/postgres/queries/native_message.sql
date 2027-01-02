-- name: NativeMessageKeys :many
SELECT * FROM native_message_keys WHERE account_id=$1 AND whatsapp_chat=$2
 AND (stanza_id=ANY(sqlc.arg(aliases)::text[]) OR message_id=ANY(sqlc.arg(aliases)::text[]));

-- name: BindNativeMessage :execrows
INSERT INTO native_message_keys(account_id,whatsapp_chat,stanza_id,message_id,sender_id,from_me)
VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING;

-- name: RetainedNativeSources :many
SELECT payload FROM whatsapp_sources WHERE account_id=$1 AND whatsapp_chat=$2
 AND payload->>'MessageID'=ANY(sqlc.arg(aliases)::text[]);

-- name: RetainedNativeCopies :many
SELECT DISTINCT whatsapp_message_id, direction FROM message_mappings WHERE account_id=$1 AND whatsapp_chat=$2
 AND whatsapp_message_id=ANY(sqlc.arg(aliases)::text[]);

-- name: NativeTextTarget :many
SELECT k.stanza_id,k.sender_id,k.from_me,s.payload,j.kind,j.dedup,j.stream,j.payload AS source_job FROM native_message_keys k
JOIN whatsapp_sources s ON s.account_id=k.account_id AND s.whatsapp_chat=k.whatsapp_chat AND s.payload->>'MessageID'=k.message_id
JOIN jobs j ON j.account_id=s.account_id AND j.id=s.job_id
WHERE k.account_id=$1 AND k.whatsapp_chat=$2 AND k.message_id=$3;

-- name: NativeReadTargets :many
SELECT k.stanza_id,k.sender_id FROM native_message_keys k
WHERE k.account_id=$1 AND k.whatsapp_chat=$2 AND NOT k.from_me
AND EXISTS (SELECT 1 FROM message_mappings m WHERE m.account_id=k.account_id AND m.whatsapp_chat=k.whatsapp_chat AND m.whatsapp_message_id=k.message_id AND m.direction='in')
AND NOT EXISTS (SELECT 1 FROM native_read_receipts r WHERE r.account_id=k.account_id AND r.whatsapp_chat=k.whatsapp_chat AND r.stanza_id=k.stanza_id)
ORDER BY k.sender_id,k.stanza_id;

-- name: ConfirmNativeRead :exec
INSERT INTO native_read_receipts(account_id,whatsapp_chat,stanza_id)
SELECT sqlc.arg(account_id),sqlc.arg(whatsapp_chat),unnest(sqlc.arg(ids)::text[]) ON CONFLICT DO NOTHING;

-- name: MatchNativeJob :one
SELECT (stream=sqlc.arg(stream) AND kind='wa' AND payload=sqlc.arg(payload)::jsonb)::boolean AS matches
FROM jobs WHERE account_id=$1 AND dedup=$2;

-- name: MatchNativeStatus :one
-- Compare all but the envelope time; return the original JSON number for
-- validation and the independent sealed media comparison.
SELECT (payload #> '{data,postedAt}')::jsonb AS posted_at
FROM jobs WHERE account_id=$1 AND dedup=$2 AND kind='wa' AND stream=sqlc.arg(stream)
 AND (payload #- '{data,postedAt}') = (sqlc.arg(payload)::jsonb #- '{data,postedAt}');

-- name: NativeSourceJobs :many
SELECT j.payload FROM whatsapp_sources s JOIN jobs j ON j.account_id=s.account_id AND j.id=s.job_id
WHERE s.account_id=$1 AND s.whatsapp_chat=$2 AND s.payload->>'MessageID'=sqlc.arg(message_id)::text
AND j.kind='wa' AND j.dedup LIKE 'wm:%';

-- name: NativeOutboundEvidence :many
-- A mapping alone (including receipt_origin='native-receipt') is not proof:
-- the Go gateway also wrote those. Return all candidates to reject ambiguity.
SELECT m.bot_id, m.telegram_chat_id, m.telegram_message_id, m.thread_id, m.scope,
       m.plan_key, p.payload AS plan, e.effect_key, e.result,
       s.person_id, COALESCE(floor(extract(epoch FROM b.paired_at)),0)::bigint AS paired_seconds,
       COALESCE(m.receipt = e.result AND m.receipt_origin='native-receipt'
         AND m.part=0 AND p.direction='out' AND p.whatsapp_chat=m.whatsapp_chat
         AND j.kind='tg' AND e.state='done'
         AND e.request=CASE WHEN p.payload->>'UseOutgoingFallback'='true'
                            THEN p.payload->'OutgoingFallback' ELSE p.payload->'Outgoing' END
         AND length(b.fingerprint)=32 AND b.fingerprint<>decode(repeat('00',32),'hex'), false)::boolean AS confirmed
FROM message_mappings m
LEFT JOIN relay_plans p ON p.account_id=m.account_id AND p.plan_key=m.plan_key
LEFT JOIN jobs j ON j.account_id=m.account_id AND j.id=p.job_id
LEFT JOIN effects e ON e.account_id=m.account_id AND e.job_id=p.job_id
 AND e.effect_key=CASE WHEN p.payload->>'UseOutgoingFallback'='true'
                       THEN (p.payload->>'Prefix')||':original' ELSE p.payload->>'Prefix' END
LEFT JOIN native_device_bindings b ON b.account_id=m.account_id
LEFT JOIN whatsapp_self s ON s.account_id=m.account_id
WHERE m.account_id=$1 AND m.whatsapp_chat=$2 AND m.whatsapp_message_id=$3 AND m.direction='out';

-- name: NativeSendAliases :many
-- Only the chat and the authenticated sender participate in a native send.
SELECT a.alias, a.canonical FROM contact_aliases a
WHERE a.account_id=sqlc.arg(account_id) AND a.canonical IN (
  SELECT c.canonical FROM contact_aliases c
  WHERE c.account_id=sqlc.arg(account_id) AND c.alias=sqlc.arg(chat)::text
  UNION SELECT sqlc.arg(chat)::text
  UNION SELECT sqlc.arg(sender)::text
);

-- name: NativeRetryEligible :one
-- Additional restrictions for responding to a retry, not for historical
-- references. NativeOutboundEvidence validates the original selected effect.
SELECT EXISTS (
  SELECT FROM message_mappings m
  JOIN relay_plans p ON p.account_id=m.account_id AND p.plan_key=m.plan_key
  JOIN jobs j ON j.account_id=p.account_id AND j.id=p.job_id
  JOIN native_device_bindings b ON b.account_id=m.account_id
  LEFT JOIN telegram_observations o ON o.account_id=m.account_id AND o.scope=m.scope
    AND o.chat_id=m.telegram_chat_id AND o.message_id=m.telegram_message_id
  WHERE m.account_id=sqlc.arg(account_id) AND m.whatsapp_chat=sqlc.arg(whatsapp_chat)
    AND m.whatsapp_message_id=sqlc.arg(stanza) AND m.direction='out'
    AND p.complete AND j.state='done' AND b.fingerprint=sqlc.arg(fingerprint)
    AND m.receipt->'timestamp'=to_jsonb(sqlc.arg(sent_at)::bigint)
    AND NOT m.deleted AND NOT COALESCE(o.deleted,false) AND COALESCE(o.thread_id,m.thread_id)=m.thread_id
    AND NOT EXISTS (SELECT FROM retired_topics t WHERE t.account_id=m.account_id
      AND t.telegram_chat_id=m.telegram_chat_id AND t.thread_id=m.thread_id)
    AND NOT EXISTS (SELECT FROM message_tombstones t WHERE t.account_id=m.account_id
      AND t.whatsapp_chat=m.whatsapp_chat AND t.message_id=m.whatsapp_message_id AND t.revoked)
    AND NOT EXISTS (SELECT FROM message_latest_edits e WHERE e.account_id=m.account_id
      AND e.whatsapp_chat=m.whatsapp_chat AND e.message_id=m.whatsapp_message_id)
    AND NOT EXISTS (SELECT FROM message_outbound_edits e WHERE e.account_id=m.account_id
      AND e.whatsapp_chat=m.whatsapp_chat AND e.message_id=m.whatsapp_message_id)
);

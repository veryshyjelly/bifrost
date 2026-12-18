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

-- name: NativeSourceJobs :many
SELECT j.payload FROM whatsapp_sources s JOIN jobs j ON j.account_id=s.account_id AND j.id=s.job_id
WHERE s.account_id=$1 AND s.whatsapp_chat=$2 AND s.payload->>'MessageID'=sqlc.arg(message_id)::text
AND j.kind='wa' AND j.dedup LIKE 'wm:%';

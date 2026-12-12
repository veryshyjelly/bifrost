-- name: NativeDeliveryPlan :one
SELECT * FROM relay_plans WHERE account_id=$1 AND plan_key=$2;
-- name: UpdateNativePlan :exec
UPDATE relay_plans SET payload=$3 WHERE account_id=$1 AND plan_key=$2;
-- name: ArchivedAsset :one
SELECT asset FROM message_assets WHERE account_id=$1 AND whatsapp_chat=$2 AND message_id=$3;
-- name: SaveArchivedAsset :exec
INSERT INTO message_assets(account_id,whatsapp_chat,message_id,asset) VALUES($1,$2,$3,$4)
ON CONFLICT(account_id,whatsapp_chat,message_id) DO UPDATE SET asset=EXCLUDED.asset;
-- name: ArchivedMedia :many
SELECT m.bot_id,m.telegram_chat_id,m.telegram_message_id,m.receipt,
COALESCE(CASE WHEN j.payload->>'bot'=m.bot_id AND jsonb_typeof(j.payload->'update'->'message')='object' THEN j.payload END,m.source_payload) AS source FROM message_mappings m
LEFT JOIN relay_plans p ON p.account_id=m.account_id AND p.plan_key=m.plan_key LEFT JOIN jobs j ON j.id=p.job_id
WHERE m.account_id=$1 AND m.whatsapp_chat=$2 AND m.whatsapp_message_id=$3 ORDER BY m.seq;
-- name: HistoryQuote :one
SELECT m.* FROM history_items h JOIN message_mappings m ON m.account_id=h.account_id AND m.plan_key=h.plan_key
LEFT JOIN telegram_observations o ON o.account_id=m.account_id AND o.scope=m.scope AND o.chat_id=m.telegram_chat_id AND o.message_id=m.telegram_message_id
WHERE h.account_id=sqlc.arg(account_id) AND h.run_id=sqlc.arg(run_id) AND h.source_id=sqlc.arg(source_id) AND h.state='done'
AND m.telegram_chat_id=sqlc.arg(telegram_chat_id)::bigint AND m.thread_id=sqlc.arg(thread_id)::bigint AND m.scope=sqlc.arg(scope)::text
AND NOT m.deleted AND NOT COALESCE(o.deleted,false) AND COALESCE(o.thread_id,m.thread_id)=sqlc.arg(thread_id)::bigint
ORDER BY m.seq DESC LIMIT 1;
-- name: RecordHistoryDay :exec
UPDATE history_runs SET payload=jsonb_set(payload,'{LastDay}',to_jsonb(sqlc.arg(day)::text)) WHERE account_id=sqlc.arg(account_id) AND run_id=sqlc.arg(run_id);
-- name: CreateNativePollAction :exec
INSERT INTO native_poll_actions(account_id,action_id,plan_key,payload) VALUES($1,$2,$3,$4);

-- name: DeliveredMediaHashes :many
-- A packet, its document fallback and a different plan can all share one blob.
-- Require affirmative delivery evidence for EVERY reference, not just one send.
WITH media AS (
 SELECT p.direction='in' AND p.complete AND j.state='done' AND j.due < now()-interval '24 hours'
        AND p.payload->>'PreparedKind' IN ('photo','video','audio','voice','document')
        AND p.payload#>>'{Message,type}' <> 'sticker'
        AND NOT EXISTS (SELECT 1 FROM effects e WHERE e.job_id=j.id AND e.state NOT IN ('done','discarded'))
        AND EXISTS (
          SELECT 1 FROM message_mappings m
          WHERE m.account_id=p.account_id AND m.plan_key=p.plan_key AND m.direction='in'
            AND m.whatsapp_chat=p.whatsapp_chat AND m.whatsapp_message_id=p.payload->>'WhatsAppMessage'
            AND m.bot_id=p.payload->>'BotID' AND m.bot_id<>'' AND NOT m.deleted
            AND NOT EXISTS (SELECT 1 FROM telegram_observations o
                WHERE o.account_id=m.account_id AND o.scope=m.scope
                  AND o.chat_id=m.telegram_chat_id AND o.message_id=m.telegram_message_id
                  AND (o.deleted OR o.thread_id<>m.thread_id))
            AND NOT EXISTS (SELECT 1 FROM retired_topics t
                WHERE t.account_id=m.account_id AND t.telegram_chat_id=m.telegram_chat_id AND t.thread_id=m.thread_id)
            AND m.receipt->>'message_id'=m.telegram_message_id::text
            AND m.receipt#>>'{chat,id}'=m.telegram_chat_id::text
            AND COALESCE(m.receipt#>>'{photo,-1,file_id}', m.receipt#>>'{video,file_id}',
                m.receipt#>>'{document,file_id}', m.receipt#>>'{audio,file_id}', m.receipt#>>'{voice,file_id}')<>''
        ) AS delivered,
        jsonb_path_query(p.payload, 'lax $.**.Hash') #>> '{}' AS digest
 FROM relay_plans p JOIN jobs j ON j.id=p.job_id AND j.account_id=p.account_id
 WHERE p.account_id=$1 AND jsonb_path_query_array(p.payload, 'lax $.**.Hash') ?| sqlc.arg(candidates)::text[]
)
SELECT media.digest::text AS hash FROM media
WHERE media.digest = ANY(sqlc.arg(candidates)::text[])
GROUP BY media.digest HAVING bool_and(media.delivered IS TRUE);

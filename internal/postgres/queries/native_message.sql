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

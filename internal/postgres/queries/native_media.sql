-- name: SaveNativeMedia :execrows
INSERT INTO native_media (account_id,session_id,whatsapp_chat,message_id,sealed)
VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING;

-- name: LoadNativeMedia :one
SELECT sealed FROM native_media WHERE account_id=$1 AND session_id=$2 AND whatsapp_chat=$3 AND message_id=$4;

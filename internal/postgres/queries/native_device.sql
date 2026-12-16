-- name: NativeDeviceFingerprint :one
SELECT fingerprint FROM native_device_bindings WHERE account_id=$1;

-- name: BindNativeDevice :execrows
INSERT INTO native_device_bindings (account_id, fingerprint) SELECT sqlc.arg(account_id)::text, sqlc.arg(fingerprint)::bytea
WHERE NOT EXISTS (SELECT FROM native_failed_links WHERE fingerprint=sqlc.arg(fingerprint))
ON CONFLICT DO NOTHING;

-- name: RetireRejectedLink :execrows
WITH rejected AS (
    DELETE FROM native_device_bindings b
    WHERE b.account_id = $1 AND b.fingerprint = $2
      AND NOT EXISTS (SELECT FROM native_media m WHERE m.account_id = b.account_id)
      AND NOT EXISTS (SELECT FROM native_message_keys k WHERE k.account_id = b.account_id)
    RETURNING account_id, fingerprint, paired_at
)
INSERT INTO native_failed_links (account_id, fingerprint, paired_at, login_code)
SELECT account_id, fingerprint, paired_at, 401 FROM rejected;

-- name: NativeLinkUnused :one
SELECT (to_regclass('native_failed_links') IS NOT NULL
    AND NOT EXISTS (SELECT FROM native_media m WHERE m.account_id=$1)
    AND NOT EXISTS (SELECT FROM native_message_keys k WHERE k.account_id=$1))::boolean AS unused;

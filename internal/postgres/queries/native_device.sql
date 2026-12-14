-- name: NativeDeviceFingerprint :one
SELECT fingerprint FROM native_device_bindings WHERE account_id=$1;

-- name: BindNativeDevice :execrows
INSERT INTO native_device_bindings (account_id, fingerprint) VALUES ($1,$2)
ON CONFLICT DO NOTHING;

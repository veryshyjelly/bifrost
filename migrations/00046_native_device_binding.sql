-- +goose Up
-- A missing row is not permission to adopt an existing device. No key material.
CREATE TABLE native_device_bindings (
  account_id text PRIMARY KEY REFERENCES bridge_identity(account_id),
  fingerprint bytea NOT NULL UNIQUE CHECK (octet_length(fingerprint) = 32),
  paired_at timestamptz NOT NULL DEFAULT now()
);

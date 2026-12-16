-- +goose Up
-- Evidence only. No reusable session material or phone numbers.
CREATE TABLE native_failed_links (
    account_id text NOT NULL REFERENCES bridge_identity(account_id),
    fingerprint bytea PRIMARY KEY CHECK (octet_length(fingerprint) = 32),
    paired_at timestamptz NOT NULL,
    retired_at timestamptz NOT NULL DEFAULT now(),
    login_code integer NOT NULL CHECK (login_code = 401)
);

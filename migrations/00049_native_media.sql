-- +goose Up
-- Authenticated download descriptors only, never attachment bytes.
CREATE TABLE native_media (
    account_id text NOT NULL REFERENCES native_device_bindings(account_id),
    session_id text NOT NULL,
    whatsapp_chat text NOT NULL,
    message_id text NOT NULL,
    sealed bytea NOT NULL CHECK (octet_length(sealed) BETWEEN 29 AND 32768),
    PRIMARY KEY (account_id, session_id, whatsapp_chat, message_id)
);

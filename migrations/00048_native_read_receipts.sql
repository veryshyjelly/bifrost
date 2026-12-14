-- +goose Up
CREATE TABLE native_read_receipts (
    account_id text NOT NULL,
    whatsapp_chat text NOT NULL,
    stanza_id text NOT NULL,
    PRIMARY KEY (account_id, whatsapp_chat, stanza_id),
    FOREIGN KEY (account_id, whatsapp_chat, stanza_id) REFERENCES native_message_keys(account_id, whatsapp_chat, stanza_id)
);

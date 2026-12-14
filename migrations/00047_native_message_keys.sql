-- +goose Up
-- Additional lookup evidence only. Never rename source snapshots, plans or receipts.
CREATE TABLE native_message_keys (
  account_id text NOT NULL REFERENCES bridge_identity(account_id),
  whatsapp_chat text NOT NULL CHECK (whatsapp_chat <> ''),
  stanza_id text NOT NULL CHECK (stanza_id <> ''),
  message_id text NOT NULL CHECK (message_id <> ''),
  sender_id text NOT NULL CHECK (sender_id <> ''),
  from_me boolean NOT NULL,
  PRIMARY KEY (account_id, whatsapp_chat, stanza_id),
  UNIQUE (account_id, whatsapp_chat, message_id)
);
CREATE INDEX whatsapp_sources_message_lookup ON whatsapp_sources(account_id, whatsapp_chat, (payload->>'MessageID'));

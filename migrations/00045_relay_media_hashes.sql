-- +goose Up
-- Check all references for a batch of existing files without revisiting the
-- payload of every historical delivery. Include outbound and fallback packets.
CREATE INDEX relay_plans_media_hashes ON relay_plans
USING gin (jsonb_path_query_array(payload, 'lax $.**.Hash'));

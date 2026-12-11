-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- The app whose workload token sent a customer message (ADR-20261209094951
-- §6). A keyless email binding reads only its own app's messages. NULL for
-- API-key sends and platform mail.
ALTER TABLE internal_mail_messages ADD COLUMN IF NOT EXISTS sender_app uuid;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE internal_mail_messages DROP COLUMN IF EXISTS sender_app;

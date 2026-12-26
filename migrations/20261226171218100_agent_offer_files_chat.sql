-- filename: 20261226171218100_agent_offer_files_chat.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 9: customers send files and hold
-- conversations with an offered agent, and an app's gregale.yaml sets its
-- agents' offers. The next migration validates the checks. Every statement
-- commits on its own, so no lock is held while the next is awaited.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- One upload: the files as one archive in the run input store. apid is the
-- only writer. account_id and tenant_id have no foreign key: a row must
-- outlive both until the sweep has removed the stored archive.
CREATE TABLE IF NOT EXISTS agent_customer_files (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id  uuid NOT NULL,
    tenant_id   uuid NOT NULL,
    sha256      text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    bytes       bigint NOT NULL CHECK (bytes >= 1),
    files       jsonb NOT NULL CHECK (jsonb_typeof(files) = 'array' AND jsonb_array_length(files) >= 1),
    ready_at    timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    CONSTRAINT agent_customer_files_archive_key UNIQUE (account_id, sha256)
);
CREATE INDEX IF NOT EXISTS agent_customer_files_tenant_idx ON agent_customer_files (tenant_id);
CREATE INDEX IF NOT EXISTS agent_customer_files_expires_idx ON agent_customer_files (expires_at);

ALTER TABLE agent_offer_revisions
    ADD COLUMN IF NOT EXISTS files text NOT NULL DEFAULT 'none',
    ADD COLUMN IF NOT EXISTS chat boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_offer_revisions'::regclass AND conname = 'agent_offer_revisions_files_check') THEN
        ALTER TABLE agent_offer_revisions ADD CONSTRAINT agent_offer_revisions_files_check
            CHECK (files IN ('none', 'optional', 'required')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- The released agent version whose offer block the offer is a copy of; null
-- for an offer made through the API.
ALTER TABLE agent_offers ADD COLUMN IF NOT EXISTS managed_version integer;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_offers'::regclass AND conname = 'agent_offers_managed_version_check') THEN
        ALTER TABLE agent_offers ADD CONSTRAINT agent_offers_managed_version_check CHECK (managed_version >= 1) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- The offer block of the version's gregale.yaml; json keeps the order of the
-- input schema's fields.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS offer json;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_offer_check') THEN
        ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_offer_check CHECK (json_typeof(offer) = 'object') NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
DROP INDEX CONCURRENTLY IF EXISTS agent_versions_offer_idx;
CREATE INDEX CONCURRENTLY agent_versions_offer_idx ON agent_versions (agent_id) WHERE offer IS NOT NULL;

-- customer_started: the tenant holds the conversation itself, so each turn is
-- one of its own starts. customer_files_id is what it sent along.
ALTER TABLE agent_conversations
    ADD COLUMN IF NOT EXISTS customer_started boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS customer_files_id uuid;
DROP INDEX CONCURRENTLY IF EXISTS agent_conversations_customer_files_idx;
CREATE INDEX CONCURRENTLY agent_conversations_customer_files_idx ON agent_conversations (customer_files_id) WHERE customer_files_id IS NOT NULL;

RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_conversations_customer_files_idx;
ALTER TABLE agent_conversations DROP COLUMN IF EXISTS customer_files_id, DROP COLUMN IF EXISTS customer_started;
DROP INDEX CONCURRENTLY IF EXISTS agent_versions_offer_idx;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS offer;
ALTER TABLE agent_offers DROP COLUMN IF EXISTS managed_version;
ALTER TABLE agent_offer_revisions DROP COLUMN IF EXISTS chat, DROP COLUMN IF EXISTS files;
DROP TABLE IF EXISTS agent_customer_files;

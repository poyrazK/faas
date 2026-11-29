-- filename: 20261129074654200_stage_identity_revocation_cascade.sql
-- migration-compat: expand
-- ADR-20261104120000 amendment 2026-11-28: a full clone copies the source
-- environment's active API consumers and keys into a stage, and a copied
-- key keeps its secret. Each copy records what it was copied from
-- (source_consumer_id, source_key_id). Revoking a consumer or key revokes
-- its copies, and theirs in turn, whatever path revokes it (N-1 included)
-- and whatever the source environment, so a revoked credential never keeps
-- working on a stage host. The link survives a rename of the source (an
-- identity link or a Stripe attach rewrites external_ref), and a consumer
-- that merely reuses a reference or prefix is not a copy and is left alone.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE api_consumers ADD COLUMN IF NOT EXISTS source_consumer_id uuid
  REFERENCES api_consumers(id) ON DELETE SET NULL;
ALTER TABLE consumer_keys ADD COLUMN IF NOT EXISTS source_key_id uuid
  REFERENCES consumer_keys(id) ON DELETE SET NULL;

-- A copy can be younger than the revocation that reaches it (the revoking
-- transaction started first and waited on the copy's lock), so the copy is
-- revoked no earlier than it was created.
CREATE OR REPLACE FUNCTION cascade_consumer_key_revocation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  UPDATE consumer_keys k SET revoked_at = GREATEST(NEW.revoked_at, k.created_at)
   WHERE k.source_key_id = NEW.id AND k.revoked_at IS NULL;
  RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS consumer_key_revocation_cascade ON consumer_keys;
CREATE TRIGGER consumer_key_revocation_cascade AFTER UPDATE OF revoked_at ON consumer_keys
  FOR EACH ROW
  WHEN (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL)
  EXECUTE FUNCTION cascade_consumer_key_revocation();

CREATE OR REPLACE FUNCTION cascade_api_consumer_revocation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  UPDATE api_consumers c SET status = 'revoked', revoked_at = GREATEST(NEW.revoked_at, c.created_at), updated_at = now()
   WHERE c.source_consumer_id = NEW.id AND c.revoked_at IS NULL;
  RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS api_consumer_revocation_cascade ON api_consumers;
CREATE TRIGGER api_consumer_revocation_cascade AFTER UPDATE OF revoked_at ON api_consumers
  FOR EACH ROW
  WHEN (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL)
  EXECUTE FUNCTION cascade_api_consumer_revocation();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS api_consumer_revocation_cascade ON api_consumers;
DROP FUNCTION IF EXISTS cascade_api_consumer_revocation();
DROP TRIGGER IF EXISTS consumer_key_revocation_cascade ON consumer_keys;
DROP FUNCTION IF EXISTS cascade_consumer_key_revocation();
ALTER TABLE consumer_keys DROP COLUMN IF EXISTS source_key_id;
ALTER TABLE api_consumers DROP COLUMN IF EXISTS source_consumer_id;
-- +goose StatementEnd

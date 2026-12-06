-- filename: 20261206091500100_secret_value_changed_at.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §1: when a sealed value last changed. No backfill: an
-- UPDATE of every row would fire the runtime-generation and release-pin
-- triggers on app_secrets. Readers use coalesce(value_changed_at, updated_at).
ALTER TABLE app_secrets ADD COLUMN IF NOT EXISTS value_changed_at timestamptz;
ALTER TABLE secret_group_values ADD COLUMN IF NOT EXISTS value_changed_at timestamptz;
ALTER TABLE project_environment_secrets ADD COLUMN IF NOT EXISTS value_changed_at timestamptz;

-- +goose StatementBegin
-- An insert is a new value (a writer may carry an earlier time, for a copy).
-- An update changes the time only when the value changed: a different value
-- hash, or, for a row without one, a new ciphertext under the same key id.
-- A reseal under a new key id keeps the value and so the time.
CREATE OR REPLACE FUNCTION secret_value_changed_at() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.value_changed_at := coalesce(NEW.value_changed_at, now());
    ELSIF (OLD.value_hash IS NOT NULL AND NEW.value_hash IS NOT NULL AND OLD.value_hash <> NEW.value_hash)
       OR ((OLD.value_hash IS NULL OR NEW.value_hash IS NULL)
           AND OLD.ciphertext IS DISTINCT FROM NEW.ciphertext
           AND OLD.kid IS NOT DISTINCT FROM NEW.kid) THEN
        NEW.value_changed_at := now();
    ELSE
        NEW.value_changed_at := OLD.value_changed_at;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['app_secrets', 'secret_group_values', 'project_environment_secrets'] LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = t::regclass AND tgname = 'secret_value_changed_at') THEN
            EXECUTE format('CREATE TRIGGER secret_value_changed_at BEFORE INSERT OR UPDATE OF ciphertext, kid, value_hash, value_changed_at ON %I FOR EACH ROW EXECUTE FUNCTION secret_value_changed_at()', t);
        END IF;
    END LOOP;
END;
$$;
-- +goose StatementEnd

COMMENT ON COLUMN app_secrets.value_changed_at IS
    'ADR-20261205144951: when the sealed value last changed (not a reseal); NULL for values last written before it, read as updated_at.';
COMMENT ON COLUMN secret_group_values.value_changed_at IS
    'ADR-20261205144951: when the sealed value last changed (not a reseal); NULL for values last written before it, read as updated_at.';
COMMENT ON COLUMN project_environment_secrets.value_changed_at IS
    'ADR-20261205144951: when the sealed value last changed (not a reseal); NULL for values last written before it, read as updated_at.';

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS secret_value_changed_at ON app_secrets;
DROP TRIGGER IF EXISTS secret_value_changed_at ON secret_group_values;
DROP TRIGGER IF EXISTS secret_value_changed_at ON project_environment_secrets;
DROP FUNCTION IF EXISTS secret_value_changed_at();
ALTER TABLE app_secrets DROP COLUMN IF EXISTS value_changed_at;
ALTER TABLE secret_group_values DROP COLUMN IF EXISTS value_changed_at;
ALTER TABLE project_environment_secrets DROP COLUMN IF EXISTS value_changed_at;

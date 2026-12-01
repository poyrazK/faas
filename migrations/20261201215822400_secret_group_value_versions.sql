-- filename: 20261201215822400_secret_group_value_versions.sql

-- ADR-20261130214124 §7: group values keep version history under
-- ADR-20261128195037's policy, so `secret-group rotate --undo` restores the
-- previous value everywhere the group reaches. A trigger copies the outgoing
-- ciphertext (never plaintext) when a value changes or a key is removed; a
-- master-key reseal keeps the value and records nothing. The last 10 versions
-- per key are kept and apid's sweeper drops rows older than 30 days. Deleting
-- the group cascades to its history, and a value removed by that cascade
-- records nothing.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS secret_group_value_versions (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    group_id       uuid NOT NULL REFERENCES secret_groups(id) ON DELETE CASCADE,
    account_id     uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    key            text NOT NULL CHECK (key ~ '^[A-Za-z][A-Za-z0-9_]*$' AND length(key) <= 128),
    ciphertext     bytea NOT NULL CHECK (octet_length(ciphertext) > 0),
    kid            text NOT NULL,
    value_hash     text NOT NULL CHECK (length(value_hash) BETWEEN 1 AND 16),
    secret_version bigint NOT NULL CHECK (secret_version >= 1),
    -- set: replaced by a new value; delete: the key was removed.
    replaced_by    text NOT NULL CHECK (replaced_by IN ('set', 'delete')),
    replaced_at    timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX IF NOT EXISTS secret_group_value_versions_key_idx
    ON secret_group_value_versions (group_id, key, id DESC);
CREATE INDEX IF NOT EXISTS secret_group_value_versions_replaced_at_idx
    ON secret_group_value_versions (replaced_at);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_secret_group_value_version() RETURNS trigger
    LANGUAGE plpgsql AS $fn$
BEGIN
    -- A cascade from the group's or owner's removal: nothing to keep.
    IF NOT EXISTS (SELECT 1 FROM secret_groups WHERE id = OLD.group_id) THEN
        RETURN NULL;
    END IF;
    INSERT INTO secret_group_value_versions (group_id, account_id, key, ciphertext, kid, value_hash, secret_version, replaced_by)
    VALUES (OLD.group_id, OLD.account_id, OLD.key, OLD.ciphertext, OLD.kid, OLD.value_hash, OLD.secret_version,
            CASE WHEN TG_OP = 'DELETE' THEN 'delete' ELSE 'set' END);
    DELETE FROM secret_group_value_versions v
     WHERE v.group_id = OLD.group_id AND v.key = OLD.key
       AND v.id NOT IN (SELECT id FROM secret_group_value_versions
                         WHERE group_id = OLD.group_id AND key = OLD.key
                         ORDER BY id DESC LIMIT 10);
    RETURN NULL;
END
$fn$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_group_value_version_on_update
    AFTER UPDATE OF ciphertext ON secret_group_values FOR EACH ROW
    WHEN (OLD.ciphertext IS DISTINCT FROM NEW.ciphertext AND OLD.value_hash IS DISTINCT FROM NEW.value_hash)
    EXECUTE FUNCTION record_secret_group_value_version();

CREATE OR REPLACE TRIGGER secret_group_value_version_on_delete
    AFTER DELETE ON secret_group_values FOR EACH ROW
    EXECUTE FUNCTION record_secret_group_value_version();

-- +goose Down
DROP TRIGGER IF EXISTS secret_group_value_version_on_delete ON secret_group_values;
DROP TRIGGER IF EXISTS secret_group_value_version_on_update ON secret_group_values;
DROP FUNCTION IF EXISTS record_secret_group_value_version();
DROP TABLE IF EXISTS secret_group_value_versions;

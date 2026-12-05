-- Link new gateway edits to the rule-set versions recorded by the same transaction.
-- Existing ledger rows keep their metadata and have no version evidence.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
ALTER TABLE edge_rule_change_log
    ADD COLUMN IF NOT EXISTS policy_transaction_id text,
    ADD COLUMN IF NOT EXISTS policy_batch_id bigint,
    ADD COLUMN IF NOT EXISTS policy_before_version integer,
    ADD COLUMN IF NOT EXISTS policy_after_version integer;

DO $install$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'edge_rule_change_log'::regclass AND conname = 'edge_rule_change_log_policy_versions_check') THEN
        ALTER TABLE edge_rule_change_log
            ADD CONSTRAINT edge_rule_change_log_policy_versions_check CHECK (
                (policy_batch_id IS NULL AND policy_before_version IS NULL AND policy_after_version IS NULL)
                OR (policy_batch_id IS NOT NULL AND policy_batch_id > 0
                  AND policy_after_version IS NOT NULL AND policy_after_version > 0
                  AND (policy_before_version IS NULL
                    OR (policy_before_version > 0 AND policy_before_version <= policy_after_version)))
            ) NOT VALID;
    END IF;
END;
$install$;

CREATE OR REPLACE FUNCTION edge_rules_record_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    owners uuid[];
BEGIN
    PERFORM pg_advisory_xact_lock(711901248671::bigint);
    IF TG_OP = 'INSERT' THEN
        owners := ARRAY[NEW.account_id];
        INSERT INTO edge_rule_change_log (app_id, rule_id, operation, match_hosts, account_ids, policy_transaction_id)
        VALUES (NEW.app_id, NEW.id, 'created', ARRAY[NEW.match_host], owners, pg_current_xact_id()::text);
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        owners := ARRAY[NEW.account_id];
        IF OLD.account_id IS DISTINCT FROM NEW.account_id THEN
            owners := ARRAY[OLD.account_id, NEW.account_id];
        END IF;
        INSERT INTO edge_rule_change_log (app_id, rule_id, operation, match_hosts, account_ids, policy_transaction_id)
        VALUES (NEW.app_id, NEW.id, 'updated', ARRAY[OLD.match_host, NEW.match_host], owners, pg_current_xact_id()::text);
        RETURN NEW;
    ELSE
        owners := ARRAY[OLD.account_id];
        INSERT INTO edge_rule_change_log (app_id, rule_id, operation, match_hosts, account_ids, policy_transaction_id)
        VALUES (OLD.app_id, OLD.id, 'deleted', ARRAY[OLD.match_host], owners, pg_current_xact_id()::text);
        RETURN OLD;
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION edge_rules_record_set_version() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    target uuid := COALESCE(NEW.app_id, OLD.app_id);
    transaction_id text := pg_current_xact_id()::text;
    snapshot jsonb;
    digest text;
    latest record;
    first_edit record;
    before_version integer;
    after_version integer;
BEGIN
    -- Keep the existing per-app version numbering and retention.
    PERFORM pg_advisory_xact_lock(hashtext('edge_rule_set_versions'), hashtext(target::text));
    snapshot := edge_rule_set_snapshot(target);
    digest := encode(sha256(convert_to(snapshot::text, 'UTF8')), 'hex');
    SELECT version, rules_sha256 INTO latest
    FROM edge_rule_set_versions
    WHERE app_id = target
    ORDER BY version DESC
    LIMIT 1;

    before_version := latest.version;
    after_version := latest.version;
    IF latest.rules_sha256 IS DISTINCT FROM digest THEN
        after_version := COALESCE(latest.version, 0) + 1;
        INSERT INTO edge_rule_set_versions (app_id, version, rules, rules_sha256, rule_count)
        VALUES (target, after_version, snapshot, digest, jsonb_array_length(snapshot));
        DELETE FROM edge_rule_set_versions
        WHERE app_id = target AND version <= after_version - 100;
    END IF;

    -- Deferred triggers see the commit's whole rule set. A common edit ID
    -- ties all mutations for this app to that exact before-and-after pair.
    SELECT id, policy_batch_id, policy_before_version INTO first_edit
    FROM edge_rule_change_log
    WHERE app_id = target AND policy_transaction_id = transaction_id
    ORDER BY id
    LIMIT 1;
    IF FOUND THEN
        IF first_edit.policy_batch_id IS NOT NULL THEN
            before_version := first_edit.policy_before_version;
        END IF;
        UPDATE edge_rule_change_log
        SET policy_batch_id = first_edit.id,
            policy_before_version = before_version,
            policy_after_version = after_version
        WHERE app_id = target AND policy_transaction_id = transaction_id
          AND (policy_batch_id IS DISTINCT FROM first_edit.id
            OR policy_before_version IS DISTINCT FROM before_version
            OR policy_after_version IS DISTINCT FROM after_version);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION edge_rules_record_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    owners uuid[];
BEGIN
    PERFORM pg_advisory_xact_lock(711901248671::bigint);
    IF TG_OP = 'INSERT' THEN
        owners := ARRAY[NEW.account_id];
        INSERT INTO edge_rule_change_log (app_id, rule_id, operation, match_hosts, account_ids)
        VALUES (NEW.app_id, NEW.id, 'created', ARRAY[NEW.match_host], owners);
        RETURN NEW;
    ELSIF TG_OP = 'UPDATE' THEN
        owners := ARRAY[NEW.account_id];
        IF OLD.account_id IS DISTINCT FROM NEW.account_id THEN
            owners := ARRAY[OLD.account_id, NEW.account_id];
        END IF;
        INSERT INTO edge_rule_change_log (app_id, rule_id, operation, match_hosts, account_ids)
        VALUES (NEW.app_id, NEW.id, 'updated', ARRAY[OLD.match_host, NEW.match_host], owners);
        RETURN NEW;
    ELSE
        owners := ARRAY[OLD.account_id];
        INSERT INTO edge_rule_change_log (app_id, rule_id, operation, match_hosts, account_ids)
        VALUES (OLD.app_id, OLD.id, 'deleted', ARRAY[OLD.match_host], owners);
        RETURN OLD;
    END IF;
END;
$$;

CREATE OR REPLACE FUNCTION edge_rules_record_set_version() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    target   uuid := COALESCE(NEW.app_id, OLD.app_id);
    snapshot jsonb;
    digest   text;
    latest   record;
BEGIN
    -- Serialize version numbering per app across concurrent commits.
    PERFORM pg_advisory_xact_lock(hashtext('edge_rule_set_versions'), hashtext(target::text));
    snapshot := edge_rule_set_snapshot(target);
    digest := encode(sha256(convert_to(snapshot::text, 'UTF8')), 'hex');
    SELECT version, rules_sha256 INTO latest
    FROM edge_rule_set_versions
    WHERE app_id = target
    ORDER BY version DESC
    LIMIT 1;
    IF FOUND AND latest.rules_sha256 = digest THEN
        RETURN NULL;
    END IF;
    INSERT INTO edge_rule_set_versions (app_id, version, rules, rules_sha256, rule_count)
    VALUES (target, COALESCE(latest.version, 0) + 1, snapshot, digest, jsonb_array_length(snapshot));
    DELETE FROM edge_rule_set_versions
    WHERE app_id = target
      AND version <= COALESCE(latest.version, 0) + 1 - 100;
    RETURN NULL;
END;
$$;
ALTER TABLE edge_rule_change_log
    DROP CONSTRAINT edge_rule_change_log_policy_versions_check,
    DROP COLUMN policy_after_version,
    DROP COLUMN policy_before_version,
    DROP COLUMN policy_batch_id,
    DROP COLUMN policy_transaction_id;
-- +goose StatementEnd

-- filename: 20261203105203269_post_quantum_mail_outbox_limits.sql
-- migration-compat: contract
-- migration-lint: allow dynamic-ddl: each DROP is followed in the same transaction by the same-named CHECK with a larger sealed-value cap, so the previous release's writes stay admitted; no table, column or name it reads goes away
-- ADR-20261203090749 slice 2, platform_mail_producer_outbox: sealed
-- verification and security-alert envelopes may grow by 3072 bytes, so a
-- value sealed to a hybrid post-quantum key fits (4096 -> 7168). Each CHECK
-- keeps its name: apid's readiness queries and later template migrations
-- look these constraints up by name. Like
-- 20261130152843100_platform_mail_managed_postgres_awake.sql it replaces a
-- CHECK in place, so only a full release applies it. Kept apart from
-- 20261203105203268_post_quantum_age_key_limits.sql so the
-- pkg/apid/mailoutbox schema projection can replay it; re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $pq_mail$
DECLARE
    target record;
    constraint_name name;
    definition text;
BEGIN
    FOR target IN SELECT * FROM (VALUES
        ('^platform_mail_producer_outbox_verification(_v2)?_check$', 'sealed_verification'),
        ('^platform_mail_producer_outbox_security_alert_check$', 'sealed_security_alert')) AS t(pattern, col)
    LOOP
        SELECT conname, pg_get_constraintdef(oid) INTO STRICT constraint_name, definition FROM pg_constraint
            WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname ~ target.pattern;
        CONTINUE WHEN position('octet_length(' || target.col || ') <= 7168' IN definition) > 0;
        IF (SELECT count(*) FROM regexp_matches(definition, 'octet_length\(' || target.col || '\) <= 4096', 'g')) <> 1 THEN
            RAISE EXCEPTION '% has an unexpected shape: %', constraint_name, definition;
        END IF;
        EXECUTE format('ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT %I', constraint_name);
        EXECUTE format('ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT %I %s NOT VALID', constraint_name,
            replace(regexp_replace(definition, '(octet_length\(' || target.col || '\) <= )4096', '\17168'), ' NOT VALID', ''));
    END LOOP;
END
$pq_mail$;
-- +goose StatementEnd

-- +goose StatementBegin
-- VALIDATE takes only a SHARE UPDATE EXCLUSIVE lock, so writes continue.
DO $pq_mail_validate$
DECLARE
    target record;
BEGIN
    FOR target IN SELECT c.conname FROM pg_constraint c
        WHERE c.conrelid = 'platform_mail_producer_outbox'::regclass AND NOT c.convalidated
          AND c.conname ~ '^platform_mail_producer_outbox_(verification(_v2)?|security_alert)_check$'
    LOOP
        EXECUTE format('ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT %I', target.conname);
    END LOOP;
END
$pq_mail_validate$;
-- +goose StatementEnd

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- The rollback runs only while every queued envelope still fits 4096 bytes:
-- Postgres checks a NOT VALID CHECK on every UPDATE, so a restored narrow
-- CHECK would fail the claim or send of a larger row. Outbox rows expire
-- within a day; wait for them or re-seal them first. The restored CHECKs are
-- NOT VALID and refuse new hybrid writes again.

-- +goose StatementBegin
DO $pq_mail$
DECLARE
    target record;
    constraint_name name;
    definition text;
BEGIN
    IF EXISTS (SELECT 1 FROM platform_mail_producer_outbox
                WHERE octet_length(sealed_verification) > 4096 OR octet_length(sealed_security_alert) > 4096) THEN
        RAISE EXCEPTION 'ADR-20261203090749 rollback: platform_mail_producer_outbox rows need the hybrid limits; let them expire or re-seal them first';
    END IF;
    FOR target IN SELECT * FROM (VALUES
        ('^platform_mail_producer_outbox_verification(_v2)?_check$', 'sealed_verification'),
        ('^platform_mail_producer_outbox_security_alert_check$', 'sealed_security_alert')) AS t(pattern, col)
    LOOP
        SELECT conname, pg_get_constraintdef(oid) INTO STRICT constraint_name, definition FROM pg_constraint
            WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname ~ target.pattern;
        CONTINUE WHEN position('octet_length(' || target.col || ') <= 7168' IN definition) = 0;
        EXECUTE format('ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT %I', constraint_name);
        EXECUTE format('ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT %I %s', constraint_name,
            replace(replace(definition, 'octet_length(' || target.col || ') <= 7168', 'octet_length(' || target.col || ') <= 4096'),
                ' NOT VALID', '') || ' NOT VALID');
    END LOOP;
END
$pq_mail$;
-- +goose StatementEnd

RESET lock_timeout;

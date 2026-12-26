-- filename: 20261226034917100_sandbox_private_callers.sql
-- migration-compat: expand
-- ADR-20261225075804: the apps a sandbox session lets call it. Each
-- row holds the address the app dials for the session, an index into the
-- service address block that is unique for the app. The upper half of the block
-- belongs to sessions, so apps now take their addresses from the lower half; an
-- app that already holds a higher one keeps it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_private_callers (
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    environment text NOT NULL CHECK (environment ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$' AND environment <> 'sandbox'),
    address_index integer NOT NULL CHECK (address_index BETWEEN 32768 AND 65534),
    issuer_key_id uuid,
    issued_by_account_session boolean NOT NULL DEFAULT false,
    PRIMARY KEY (sandbox_id, app_id, environment)
);
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_private_callers_address_uniq ON sandbox_private_callers (app_id, address_index);

CREATE TABLE IF NOT EXISTS sandbox_private_caller_cursors (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    last_index integer NOT NULL CHECK (last_index BETWEEN 32768 AND 65534)
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION allocate_app_service_address_index(p_account_id uuid) RETURNS integer
    LANGUAGE plpgsql
    AS $$
DECLARE
    next_index integer;
BEGIN
    -- The upsert's row lock serializes allocations within one account.
    INSERT INTO app_service_address_cursors AS c (account_id, last_index)
    VALUES (p_account_id, 1)
    ON CONFLICT (account_id) DO UPDATE
       SET last_index = c.last_index + 1
     WHERE c.last_index < 32767
    RETURNING c.last_index INTO next_index;
    IF next_index IS NOT NULL THEN
        RETURN next_index;
    END IF;

    -- The account has used the whole range. Take any index that is free or
    -- held only by a tombstone past the quarantine.
    PERFORM 1 FROM app_service_address_cursors WHERE account_id = p_account_id FOR UPDATE;
    SELECT s.i
      INTO next_index
      FROM generate_series(1, 32767) AS s(i)
     WHERE NOT EXISTS (
            SELECT 1
              FROM apps a
             WHERE a.account_id = p_account_id
               AND a.service_address_index = s.i
               AND NOT (a.status = 'deleted'
                        AND coalesce(a.deleted_at, '-infinity'::timestamptz) < now() - interval '24 hours'))
     LIMIT 1;
    IF next_index IS NULL THEN
        -- Exhausted: the app keeps HTTP service calls through the bridge
        -- address; it just has no private TCP address.
        RETURN NULL;
    END IF;
    UPDATE apps
       SET service_address_index = NULL
     WHERE account_id = p_account_id
       AND service_address_index = next_index;
    RETURN next_index;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION allocate_app_service_address_index(p_account_id uuid) RETURNS integer
    LANGUAGE plpgsql
    AS $$
DECLARE
    next_index integer;
BEGIN
    -- The upsert's row lock serializes allocations within one account.
    INSERT INTO app_service_address_cursors AS c (account_id, last_index)
    VALUES (p_account_id, 1)
    ON CONFLICT (account_id) DO UPDATE
       SET last_index = c.last_index + 1
     WHERE c.last_index < 65534
    RETURNING c.last_index INTO next_index;
    IF next_index IS NOT NULL THEN
        RETURN next_index;
    END IF;

    -- The account has used the whole range. Take any index that is free or
    -- held only by a tombstone past the quarantine.
    PERFORM 1 FROM app_service_address_cursors WHERE account_id = p_account_id FOR UPDATE;
    SELECT s.i
      INTO next_index
      FROM generate_series(1, 65534) AS s(i)
     WHERE NOT EXISTS (
            SELECT 1
              FROM apps a
             WHERE a.account_id = p_account_id
               AND a.service_address_index = s.i
               AND NOT (a.status = 'deleted'
                        AND coalesce(a.deleted_at, '-infinity'::timestamptz) < now() - interval '24 hours'))
     LIMIT 1;
    IF next_index IS NULL THEN
        -- Exhausted: the app keeps HTTP service calls through the bridge
        -- address; it just has no private TCP address.
        RETURN NULL;
    END IF;
    UPDATE apps
       SET service_address_index = NULL
     WHERE account_id = p_account_id
       AND service_address_index = next_index;
    RETURN next_index;
END;
$$;
-- +goose StatementEnd
DROP TABLE IF EXISTS sandbox_private_caller_cursors;
DROP TABLE IF EXISTS sandbox_private_callers;

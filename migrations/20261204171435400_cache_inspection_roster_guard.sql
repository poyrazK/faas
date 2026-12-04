-- filename: 20261204171435400_cache_inspection_roster_guard.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS cache_inspection_roster_guard (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    generation bigint NOT NULL DEFAULT 1,
    observed_at timestamptz
);

INSERT INTO cache_inspection_roster_guard DEFAULT VALUES ON CONFLICT (singleton) DO NOTHING;

-- +goose StatementBegin
DO $migration$
BEGIN
    IF to_regprocedure(format('%I.invalidate_cache_inspection_roster()', current_schema())) IS NULL THEN
        CREATE FUNCTION invalidate_cache_inspection_roster() RETURNS trigger
        LANGUAGE plpgsql AS $$
        DECLARE
            old_target text;
            new_target text;
        BEGIN
            IF TG_OP <> 'INSERT' AND OLD.active THEN
                old_target := NULLIF(BTRIM(OLD.gateway_target_url), '');
            END IF;
            IF TG_OP <> 'DELETE' AND NEW.active THEN
                new_target := NULLIF(BTRIM(NEW.gateway_target_url), '');
            END IF;
            IF old_target IS DISTINCT FROM new_target OR
               (TG_OP = 'UPDATE' AND new_target IS NOT NULL AND OLD.id IS DISTINCT FROM NEW.id) THEN
                UPDATE cache_inspection_roster_guard
                -- An addition changes the roster but cannot leave an unchecked
                -- endpoint in a cached public snapshot.
                SET generation = generation + 1,
                    observed_at = CASE WHEN old_target IS NOT NULL THEN NULL ELSE observed_at END;
            END IF;
            RETURN NULL;
        END;
        $$;
    END IF;
END;
$migration$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'compute_nodes'::regclass AND tgname = 'cache_inspection_roster_changed'
    ) THEN
        CREATE TRIGGER cache_inspection_roster_changed
        AFTER INSERT OR UPDATE OF lifecycle, gateway_target_url, id OR DELETE ON compute_nodes
        FOR EACH ROW EXECUTE FUNCTION invalidate_cache_inspection_roster();
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER cache_inspection_roster_changed ON compute_nodes;
DROP FUNCTION invalidate_cache_inspection_roster();
DROP TABLE cache_inspection_roster_guard;

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Older receipts do not establish the target's committed traffic weight.
ALTER TABLE deployment_first_traffic ADD COLUMN IF NOT EXISTS entered_at_full_traffic boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_deployment_first_traffic() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    lane text := CASE WHEN NEW.scope = 'default' THEN 'production' ELSE NEW.scope END;
    lane_key text := NEW.app_id::text || ':' || lane;
    previous jsonb := nullif(current_setting('gregale.first_traffic_baselines', true), '')::jsonb -> lane_key;
BEGIN
    -- Restoring a deployment that served before the migration has no first
    -- traffic evidence. Existing receipts also survive every later activation.
    IF TG_OP = 'UPDATE' AND (OLD.serving_ended_at IS NOT NULL OR OLD.status IN ('superseded', 'parked')) THEN
        RETURN NULL;
    END IF;
    IF jsonb_typeof(previous) IS DISTINCT FROM 'array' THEN RETURN NULL; END IF;
    IF EXISTS (SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id = r.id
                WHERE r.active AND r.environment_slug = lane AND m.app_id = NEW.app_id) THEN
        RETURN NULL;
    END IF;

    -- A provisional transition withdrawn in the same transaction never
    -- routed traffic. Named production also takes precedence over default.
    INSERT INTO deployment_first_traffic (deployment_id, serving_before, entered_at_full_traffic)
    SELECT d.id, previous,
           d.traffic_percent = 100 AND NOT EXISTS (
               SELECT 1 FROM deployments sibling
                WHERE sibling.app_id = d.app_id AND sibling.scope = d.scope AND sibling.id <> d.id
                  AND sibling.status = 'live' AND sibling.traffic_percent > 0
           )
    FROM deployments d
     WHERE d.id = NEW.id AND d.status = 'live' AND d.traffic_percent > 0
       AND (d.scope <> 'default' OR NOT EXISTS (
           SELECT 1 FROM deployments named WHERE named.app_id = d.app_id AND named.scope = 'production'
            AND named.status = 'live' AND named.traffic_percent > 0
       ))
    ON CONFLICT (deployment_id) DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_deployment_first_traffic() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    lane text := CASE WHEN NEW.scope = 'default' THEN 'production' ELSE NEW.scope END;
    lane_key text := NEW.app_id::text || ':' || lane;
    previous jsonb := nullif(current_setting('gregale.first_traffic_baselines', true), '')::jsonb -> lane_key;
BEGIN
    -- Restoring a deployment that served before the migration has no first
    -- traffic evidence. Existing receipts also survive every later activation.
    IF TG_OP = 'UPDATE' AND (OLD.serving_ended_at IS NOT NULL OR OLD.status IN ('superseded', 'parked')) THEN
        RETURN NULL;
    END IF;
    IF jsonb_typeof(previous) IS DISTINCT FROM 'array' THEN RETURN NULL; END IF;
    IF EXISTS (SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id = r.id
                WHERE r.active AND r.environment_slug = lane AND m.app_id = NEW.app_id) THEN
        RETURN NULL;
    END IF;

    -- A provisional transition withdrawn in the same transaction never
    -- routed traffic. Named production also takes precedence over default.
    INSERT INTO deployment_first_traffic (deployment_id, serving_before)
    SELECT d.id, previous FROM deployments d
     WHERE d.id = NEW.id AND d.status = 'live' AND d.traffic_percent > 0
       AND (d.scope <> 'default' OR NOT EXISTS (
           SELECT 1 FROM deployments named WHERE named.app_id = d.app_id AND named.scope = 'production'
            AND named.status = 'live' AND named.traffic_percent > 0
       ))
    ON CONFLICT (deployment_id) DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

ALTER TABLE deployment_first_traffic DROP COLUMN entered_at_full_traffic;

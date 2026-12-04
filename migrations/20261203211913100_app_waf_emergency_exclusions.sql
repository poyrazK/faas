-- filename: 20261203211913100_app_waf_emergency_exclusions.sql

-- ADR-20261202210153 decision 6: a customer can exclude a Gregale WAF
-- emergency rule (GM-NNNN) for one app. apid owns the rows; gateways read an
-- app's exclusions with the app, so a change notifies app_changed and each
-- gateway drops the app from its cache.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS app_waf_emergency_exclusions (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    rule_id text NOT NULL,
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, rule_id),
    CONSTRAINT app_waf_emergency_exclusions_rule_id_shape CHECK (rule_id ~ '^GM-[0-9]{4}$' AND rule_id <> 'GM-0000')
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_waf_emergency_exclusions_notify() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    changed_app uuid := CASE WHEN TG_OP = 'DELETE' THEN OLD.app_id ELSE NEW.app_id END;
BEGIN
    PERFORM pg_notify('app_changed', json_build_object('kind', 'updated', 'app_id', changed_app::text)::text);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS app_waf_emergency_exclusions_notify ON app_waf_emergency_exclusions;
CREATE TRIGGER app_waf_emergency_exclusions_notify
    AFTER INSERT OR DELETE ON app_waf_emergency_exclusions
    FOR EACH ROW EXECUTE FUNCTION app_waf_emergency_exclusions_notify();

-- +goose Down
DROP TRIGGER IF EXISTS app_waf_emergency_exclusions_notify ON app_waf_emergency_exclusions;
DROP FUNCTION IF EXISTS app_waf_emergency_exclusions_notify();
DROP TABLE IF EXISTS app_waf_emergency_exclusions;

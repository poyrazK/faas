-- migration-compat: expand
-- filename: 20261211181908500_issue_customer_links.sql

-- ADR-20261209093623 slice 4: issue links and the resolved notice. An owner
-- links an issue to the platform tenants (customers) it hurt; when the issue
-- resolves, the gregale.issues issue.resolved event carries those tenants'
-- IDs and external refs (IDs only) as linked_customers, so a workflow
-- starter can tell them it is fixed. apid is the only writer. Links live on
-- the canonical issue of a merged group, the one issue that publishes.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS issue_customer_links (
    issue_id             uuid NOT NULL REFERENCES app_issues(id) ON DELETE CASCADE,
    platform_tenant_id   uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    account_id           uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id               uuid NOT NULL,
    source               text NOT NULL,
    linked_by_account_id uuid,
    created_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, platform_tenant_id),
    CONSTRAINT issue_customer_links_source_chk CHECK (source IN ('manual', 'affected'))
);
CREATE INDEX IF NOT EXISTS issue_customer_links_tenant_idx
  ON issue_customer_links (platform_tenant_id, issue_id);

COMMENT ON TABLE issue_customer_links IS
  'Customers (platform tenants) an owner linked to an issue (ADR-20261209093623 slice 4).';

-- The linked customers of an issue, oldest link first, for issue.resolved.
-- NULL when there are none, so the event key is left out. A customer that an
-- Auth app's organization link made also carries that app and organization
-- (IDs only), so a workflow can notify the organization through the app.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_linked_customers(issue uuid) RETURNS jsonb
    LANGUAGE sql STABLE
    AS $$
    SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object('id', t.id, 'external_ref', t.external_ref,
                         'auth_app_id', o.app_id, 'auth_org_id', o.org_id))
                     ORDER BY l.created_at, t.id)
    FROM issue_customer_links l
    JOIN platform_tenants t ON t.id = l.platform_tenant_id AND t.account_id = l.account_id
    LEFT JOIN LATERAL (
        SELECT a.app_id, a.org_id FROM auth_customer_orgs a
        WHERE a.platform_tenant_id = t.id AND a.account_id = t.account_id AND a.status = 'linked'
        ORDER BY a.updated_at DESC, a.app_id LIMIT 1
    ) o ON true
    WHERE l.issue_id = issue
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_issue_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    base jsonb;
    environment uuid;
    producer text := 'app:' || NEW.app_id::text;
BEGIN
    -- Every occurrence rewrites state and regression_count; most change
    -- nothing, so leave before any lookup.
    IF TG_OP = 'UPDATE' AND NEW.regression_count IS NOT DISTINCT FROM OLD.regression_count
       AND NEW.state IS NOT DISTINCT FROM OLD.state
       AND NEW.assignee_account_id IS NOT DISTINCT FROM OLD.assignee_account_id
       AND NEW.assignee_team_id IS NOT DISTINCT FROM OLD.assignee_team_id THEN
        RETURN NULL;
    END IF;
    -- A member of a merged group follows its canonical issue: one action on
    -- the group is one event, the canonical issue's.
    IF EXISTS (SELECT 1 FROM issue_group_links l WHERE l.issue_id = NEW.id) THEN
        RETURN NULL;
    END IF;
    base := jsonb_build_object('app_id', NEW.app_id, 'issue_id', NEW.id,
        'environment', CASE WHEN COALESCE(NULLIF(NEW.environment, ''), 'default') IN ('default', 'production')
                            THEN 'production' ELSE NEW.environment END);
    environment := platform_event_scope_environment(NEW.app_id, NEW.environment);
    IF environment IS NULL AND COALESCE(NULLIF(NEW.environment, ''), 'default') NOT IN ('default', 'production') THEN
        -- A stage with no project environment publishes nothing: unstamped,
        -- it would reach production (ADR-20261207230000 §5).
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues', 'issue.created', base, environment, producer);
        RETURN NULL;
    END IF;
    IF NEW.regression_count > OLD.regression_count THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues', 'issue.regressed',
            base || jsonb_build_object('regression_count', NEW.regression_count), environment, producer);
    ELSIF NEW.state IS DISTINCT FROM OLD.state THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues',
            CASE NEW.state WHEN 'resolved' THEN 'issue.resolved' WHEN 'ignored' THEN 'issue.ignored'
                           ELSE 'issue.reopened' END,
            base || jsonb_strip_nulls(jsonb_build_object('state', NEW.state,
                'fixed_deployment_id', CASE WHEN NEW.state = 'resolved' THEN NEW.fixed_deployment_id END,
                'linked_customers', CASE WHEN NEW.state = 'resolved' THEN issue_linked_customers(NEW.id) END)),
            environment, producer);
    END IF;
    IF NEW.assignee_account_id IS DISTINCT FROM OLD.assignee_account_id
       OR NEW.assignee_team_id IS DISTINCT FROM OLD.assignee_team_id THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues', 'issue.assigned',
            base || jsonb_strip_nulls(jsonb_build_object('assignee_account_id', NEW.assignee_account_id,
                                                         'assignee_team_id', NEW.assignee_team_id)),
            environment, producer);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_issue_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    base jsonb;
    environment uuid;
    producer text := 'app:' || NEW.app_id::text;
BEGIN
    -- Every occurrence rewrites state and regression_count; most change
    -- nothing, so leave before any lookup.
    IF TG_OP = 'UPDATE' AND NEW.regression_count IS NOT DISTINCT FROM OLD.regression_count
       AND NEW.state IS NOT DISTINCT FROM OLD.state
       AND NEW.assignee_account_id IS NOT DISTINCT FROM OLD.assignee_account_id
       AND NEW.assignee_team_id IS NOT DISTINCT FROM OLD.assignee_team_id THEN
        RETURN NULL;
    END IF;
    -- A member of a merged group follows its canonical issue: one action on
    -- the group is one event, the canonical issue's.
    IF EXISTS (SELECT 1 FROM issue_group_links l WHERE l.issue_id = NEW.id) THEN
        RETURN NULL;
    END IF;
    base := jsonb_build_object('app_id', NEW.app_id, 'issue_id', NEW.id,
        'environment', CASE WHEN COALESCE(NULLIF(NEW.environment, ''), 'default') IN ('default', 'production')
                            THEN 'production' ELSE NEW.environment END);
    environment := platform_event_scope_environment(NEW.app_id, NEW.environment);
    IF environment IS NULL AND COALESCE(NULLIF(NEW.environment, ''), 'default') NOT IN ('default', 'production') THEN
        -- A stage with no project environment publishes nothing: unstamped,
        -- it would reach production (ADR-20261207230000 §5).
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues', 'issue.created', base, environment, producer);
        RETURN NULL;
    END IF;
    IF NEW.regression_count > OLD.regression_count THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues', 'issue.regressed',
            base || jsonb_build_object('regression_count', NEW.regression_count), environment, producer);
    ELSIF NEW.state IS DISTINCT FROM OLD.state THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues',
            CASE NEW.state WHEN 'resolved' THEN 'issue.resolved' WHEN 'ignored' THEN 'issue.ignored'
                           ELSE 'issue.reopened' END,
            base || jsonb_strip_nulls(jsonb_build_object('state', NEW.state,
                'fixed_deployment_id', CASE WHEN NEW.state = 'resolved' THEN NEW.fixed_deployment_id END)),
            environment, producer);
    END IF;
    IF NEW.assignee_account_id IS DISTINCT FROM OLD.assignee_account_id
       OR NEW.assignee_team_id IS DISTINCT FROM OLD.assignee_team_id THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.issues', 'issue.assigned',
            base || jsonb_strip_nulls(jsonb_build_object('assignee_account_id', NEW.assignee_account_id,
                                                         'assignee_team_id', NEW.assignee_team_id)),
            environment, producer);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
DROP FUNCTION IF EXISTS issue_linked_customers(uuid);
DROP TABLE IF EXISTS issue_customer_links;

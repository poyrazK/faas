-- filename: 20261208094316200_platform_event_families.sql
-- migration-compat: expand

-- ADR-20261207230000 slices 2-5: Product Control, Issues, jobs, builds,
-- apps (park/wake), alerts, budgets, managed Postgres and custom domains
-- publish platform events in the transaction of the change, through
-- publish_platform_event (20261208094316100). Each is kept only when a
-- subscription or workflow receives it. Data is IDs and small facts only:
-- no names, titles, messages or other text a person wrote.
--
-- No transaction: each statement commits on its own, so no step holds locks
-- on more than one existing table (migration-lint lock-fanout). Every step
-- is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains') $$;
-- +goose StatementEnd

-- The project environment a scope of an app's project names, or NULL for
-- production and project-less apps (DeploymentEventEnvironment).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform_event_scope_environment(p_app uuid, p_scope text) RETURNS uuid
    LANGUAGE sql STABLE
    AS $$
    SELECT e.id FROM apps a JOIN project_environments e ON e.project_id = a.project_id
     WHERE a.id = p_app AND e.slug = p_scope
       AND COALESCE(NULLIF(p_scope, ''), 'default') NOT IN ('default', 'production')
$$;
-- +goose StatementEnd

-- gregale.product: Product Control customer lifecycle.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_customer_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    base jsonb := jsonb_build_object('app_id', NEW.app_id, 'tenant_id', NEW.tenant_id);
    producer text := 'app:' || NEW.app_id::text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.product', 'product.customer.created',
            base || jsonb_build_object('plan', NEW.plan, 'revision', NEW.revision,
                                       'trial', NEW.trial_ends_at IS NOT NULL), NULL, producer);
        RETURN NULL;
    END IF;
    IF OLD.trial_resolved_at IS NULL AND NEW.trial_resolved_at IS NOT NULL THEN
        IF NEW.plan IS DISTINCT FROM OLD.plan THEN
            PERFORM publish_platform_event(NEW.account_id, 'gregale.product', 'product.customer.trial_fell_back',
                base || jsonb_build_object('plan', NEW.plan, 'previous_plan', OLD.plan), NULL, producer);
        ELSE
            PERFORM publish_platform_event(NEW.account_id, 'gregale.product', 'product.customer.trial_converted',
                base || jsonb_build_object('plan', NEW.plan), NULL, producer);
        END IF;
    ELSIF NEW.plan IS DISTINCT FROM OLD.plan OR NEW.revision IS DISTINCT FROM OLD.revision THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.product', 'product.customer.plan_changed',
            base || jsonb_build_object('plan', NEW.plan, 'previous_plan', OLD.plan, 'revision', NEW.revision),
            NULL, producer);
    END IF;
    IF (OLD.payment_method_at IS NULL) <> (NEW.payment_method_at IS NULL) THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.product',
            CASE WHEN NEW.payment_method_at IS NULL THEN 'product.customer.payment_method_removed'
                 ELSE 'product.customer.payment_method_saved' END, base, NULL, producer);
    END IF;
    IF NEW.suspended IS DISTINCT FROM OLD.suspended THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.product',
            CASE WHEN NEW.suspended THEN 'product.customer.suspended' ELSE 'product.customer.unsuspended' END,
            base, NULL, producer);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER product_control_customers_platform_events
AFTER INSERT OR UPDATE OF plan, revision, suspended, payment_method_at, trial_resolved_at ON product_control_customers
FOR EACH ROW EXECUTE FUNCTION publish_product_customer_platform_events();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_overdue_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.product', 'product.customer.overdue_blocked',
            jsonb_build_object('app_id', NEW.app_id, 'tenant_id', NEW.tenant_id,
                               'document_id', NEW.document_id, 'due_at', NEW.due_at),
            NULL, 'app:' || NEW.app_id::text);
        RETURN NULL;
    END IF;
    -- A hold removed because its app or account is going away (a cascade
    -- or a purge) is no payment: only a lift on a live app is an event.
    IF NOT EXISTS (SELECT 1 FROM apps a JOIN accounts ac ON ac.id = a.account_id
                    WHERE a.id = OLD.app_id AND a.status <> 'deleted' AND ac.status <> 'deleted_pending') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_platform_event(OLD.account_id, 'gregale.product', 'product.customer.overdue_unblocked',
        jsonb_build_object('app_id', OLD.app_id, 'tenant_id', OLD.tenant_id, 'document_id', OLD.document_id),
        NULL, 'app:' || OLD.app_id::text);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER product_control_overdue_holds_platform_events
AFTER INSERT OR DELETE ON product_control_overdue_holds
FOR EACH ROW EXECUTE FUNCTION publish_product_overdue_platform_events();

-- gregale.issues: issue lifecycle. Titles and messages stay out.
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

CREATE OR REPLACE TRIGGER app_issues_platform_events
AFTER INSERT OR UPDATE OF state, regression_count, assignee_account_id, assignee_team_id ON app_issues
FOR EACH ROW EXECUTE FUNCTION publish_issue_platform_events();

-- gregale.jobs: a job run reaching a terminal status.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_job_run_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.aggregate_status IS NOT DISTINCT FROM OLD.aggregate_status
       OR NEW.aggregate_status NOT IN ('succeeded', 'failed', 'cancelled', 'dead_letter')
       OR OLD.aggregate_status IN ('succeeded', 'failed', 'cancelled', 'dead_letter') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_platform_event(NEW.account_id, 'gregale.jobs', 'job.run_finished',
        jsonb_build_object('job_id', NEW.job_id, 'run_id', NEW.id, 'status', NEW.aggregate_status,
                           'tasks_succeeded', NEW.tasks_succeeded, 'tasks_failed', NEW.tasks_failed,
                           'tasks_cancelled', NEW.tasks_cancelled),
        NULL, NULL);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER job_runs_platform_events
AFTER UPDATE OF aggregate_status ON job_runs
FOR EACH ROW EXECUTE FUNCTION publish_job_run_platform_events();

-- gregale.builds: a build succeeding or failing.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_build_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    dep record;
BEGIN
    IF NEW.status IS NOT DISTINCT FROM OLD.status OR NEW.status NOT IN ('succeeded', 'failed') THEN
        RETURN NULL;
    END IF;
    SELECT d.app_id, d.scope, a.account_id INTO dep
      FROM deployments d JOIN apps a ON a.id = d.app_id WHERE d.id = NEW.deployment_id;
    IF NOT FOUND OR (COALESCE(NULLIF(dep.scope, ''), 'default') NOT IN ('default', 'production')
                     AND platform_event_scope_environment(dep.app_id, dep.scope) IS NULL) THEN
        -- A stage scope without a project environment publishes nothing:
        -- unstamped, it would reach production (ADR-20261207230000 §5).
        RETURN NULL;
    END IF;
    PERFORM publish_platform_event(dep.account_id, 'gregale.builds', 'build.' || NEW.status,
        jsonb_build_object('app_id', dep.app_id, 'deployment_id', NEW.deployment_id, 'build_id', NEW.id,
                           'status', NEW.status)
        || jsonb_strip_nulls(jsonb_build_object('failure_class',
               CASE WHEN NEW.status = 'failed' THEN NULLIF(NEW.failure_class, '') END)),
        platform_event_scope_environment(dep.app_id, dep.scope), 'app:' || dep.app_id::text);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER builds_platform_events
AFTER UPDATE OF status ON builds
FOR EACH ROW EXECUTE FUNCTION publish_build_platform_events();

-- gregale.apps: a park or wake transition completing.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_app_transition_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    app_account uuid;
BEGIN
    IF OLD.completed_at IS NOT NULL OR NEW.completed_at IS NULL THEN
        RETURN NULL;
    END IF;
    SELECT a.account_id INTO app_account FROM apps a WHERE a.id = NEW.app_id;
    IF app_account IS NULL THEN
        RETURN NULL;
    END IF;
    PERFORM publish_platform_event(app_account, 'gregale.apps', TG_ARGV[0],
        jsonb_build_object('app_id', NEW.app_id, 'transition_id', NEW.id), NULL, 'app:' || NEW.app_id::text);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER app_wake_transitions_platform_events
AFTER UPDATE OF completed_at ON app_wake_transitions
FOR EACH ROW EXECUTE FUNCTION publish_app_transition_platform_events('app.woken');

CREATE OR REPLACE TRIGGER app_park_transitions_platform_events
AFTER UPDATE OF completed_at ON app_park_transitions
FOR EACH ROW EXECUTE FUNCTION publish_app_transition_platform_events('app.parked');

-- gregale.alerts: an alert episode opening or resolving. The rule's name
-- is the customer's text and stays out; its metric is a fixed vocabulary.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_alert_episode_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    rule record;
    app uuid;
    metric text;
    producer text;
BEGIN
    IF TG_OP = 'UPDATE' AND NOT (OLD.resolved_at IS NULL AND NEW.resolved_at IS NOT NULL) THEN
        RETURN NULL;
    END IF;
    -- A live rule's episode carries only its rule: the app, metric, company
    -- and environment are the rule's (the episode keeps its own copies only
    -- once the rule is deleted).
    SELECT r.app_id, r.metric, r.org_id, r.environment_id INTO rule FROM alert_rules r WHERE r.id = NEW.rule_id;
    app := COALESCE(NEW.app_id, rule.app_id);
    metric := COALESCE(NEW.rule_metric, rule.metric);
    IF app IS NOT NULL THEN
        producer := 'app:' || app::text;
    ELSIF rule.org_id IS NOT NULL THEN
        producer := 'org:' || rule.org_id::text;
    END IF;
    PERFORM publish_platform_event(NEW.account_id, 'gregale.alerts',
        CASE WHEN TG_OP = 'INSERT' THEN 'alert.opened' ELSE 'alert.resolved' END,
        jsonb_build_object('rule_id', NEW.rule_id, 'episode_id', NEW.id, 'opened_at', NEW.opened_at)
        || jsonb_strip_nulls(jsonb_build_object('app_id', app, 'metric', metric,
                                                'resolved_at', NEW.resolved_at)),
        rule.environment_id, producer);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER alert_episodes_platform_events
AFTER INSERT OR UPDATE OF resolved_at ON alert_episodes
FOR EACH ROW EXECUTE FUNCTION publish_alert_episode_platform_events();

-- gregale.budgets: a financial budget crossing a threshold or stopping work.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_budget_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_TABLE_NAME = 'financial_budget_alerts' THEN
        PERFORM publish_platform_event(NEW.account_id, 'gregale.budgets', 'budget.threshold_crossed',
            jsonb_build_object('policy_id', NEW.policy_id, 'revision', NEW.revision,
                               'period_start', NEW.period_start, 'threshold_millicents', NEW.threshold_millicents),
            NULL, NULL);
    ELSE
        PERFORM publish_platform_event(NEW.account_id, 'gregale.budgets', 'budget.stopped',
            jsonb_build_object('policy_id', NEW.policy_id, 'revision', NEW.revision,
                               'period_start', NEW.period_start, 'period_end', NEW.period_end,
                               'resume_rule', NEW.resume_rule),
            NULL, NULL);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER financial_budget_alerts_platform_events
AFTER INSERT ON financial_budget_alerts
FOR EACH ROW EXECUTE FUNCTION publish_budget_platform_events();

CREATE OR REPLACE TRIGGER financial_budget_stops_platform_events
AFTER INSERT ON financial_budget_stops
FOR EACH ROW EXECUTE FUNCTION publish_budget_platform_events();

-- gregale.postgres: a managed database becoming ready, failing or deleted.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_managed_postgres_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state IS NOT DISTINCT FROM OLD.state OR NEW.state NOT IN ('ready', 'failed', 'deleted') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_platform_event(NEW.account_id, 'gregale.postgres', 'postgres.' || NEW.state,
        jsonb_build_object('database_id', NEW.id, 'state', NEW.state, 'previous_state', OLD.state)
        || jsonb_strip_nulls(jsonb_build_object('error_code',
               CASE WHEN NEW.state = 'failed' THEN NULLIF(NEW.last_error_code, '') END)),
        NULL, CASE WHEN NEW.org_id IS NOT NULL THEN 'org:' || NEW.org_id::text END);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER managed_postgres_databases_platform_events
AFTER UPDATE OF state ON managed_postgres_databases
FOR EACH ROW EXECUTE FUNCTION publish_managed_postgres_platform_events();

-- gregale.domains: a custom domain verifying, or its certificate being
-- issued or failing.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_custom_domain_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    app_account uuid;
    base jsonb := jsonb_build_object('app_id', NEW.app_id, 'domain', NEW.domain::text);
    -- A domain bound to the production environment's row is production's
    -- (AccountEventEnvironment): only a stage stamps the event.
    environment uuid := (SELECT e.id FROM project_environments e
                          WHERE e.id = NEW.environment_id AND e.slug NOT IN ('default', 'production'));
BEGIN
    SELECT a.account_id INTO app_account FROM apps a WHERE a.id = NEW.app_id;
    IF app_account IS NULL THEN
        RETURN NULL;
    END IF;
    IF OLD.verified_at IS NULL AND NEW.verified_at IS NOT NULL THEN
        PERFORM publish_platform_event(app_account, 'gregale.domains', 'domain.verified', base,
                                       environment, 'app:' || NEW.app_id::text);
    END IF;
    IF NEW.cert_status IS DISTINCT FROM OLD.cert_status AND NEW.cert_status IN ('issued', 'failed') THEN
        PERFORM publish_platform_event(app_account, 'gregale.domains',
            CASE NEW.cert_status WHEN 'issued' THEN 'domain.certificate_issued' ELSE 'domain.certificate_failed' END,
            base || jsonb_strip_nulls(jsonb_build_object('cert_expires_at',
                CASE WHEN NEW.cert_status = 'issued' THEN NEW.cert_expires_at END)),
            environment, 'app:' || NEW.app_id::text);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER custom_domains_platform_events
AFTER UPDATE OF verified_at, cert_status ON custom_domains
FOR EACH ROW EXECUTE FUNCTION publish_custom_domain_platform_events();

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS custom_domains_platform_events ON custom_domains;
DROP TRIGGER IF EXISTS managed_postgres_databases_platform_events ON managed_postgres_databases;
DROP TRIGGER IF EXISTS financial_budget_stops_platform_events ON financial_budget_stops;
DROP TRIGGER IF EXISTS financial_budget_alerts_platform_events ON financial_budget_alerts;
DROP TRIGGER IF EXISTS alert_episodes_platform_events ON alert_episodes;
DROP TRIGGER IF EXISTS app_park_transitions_platform_events ON app_park_transitions;
DROP TRIGGER IF EXISTS app_wake_transitions_platform_events ON app_wake_transitions;
DROP TRIGGER IF EXISTS builds_platform_events ON builds;
DROP TRIGGER IF EXISTS job_runs_platform_events ON job_runs;
DROP TRIGGER IF EXISTS app_issues_platform_events ON app_issues;
DROP TRIGGER IF EXISTS product_control_overdue_holds_platform_events ON product_control_overdue_holds;
DROP TRIGGER IF EXISTS product_control_customers_platform_events ON product_control_customers;
DROP FUNCTION IF EXISTS publish_custom_domain_platform_events();
DROP FUNCTION IF EXISTS publish_managed_postgres_platform_events();
DROP FUNCTION IF EXISTS publish_budget_platform_events();
DROP FUNCTION IF EXISTS publish_alert_episode_platform_events();
DROP FUNCTION IF EXISTS publish_app_transition_platform_events();
DROP FUNCTION IF EXISTS publish_build_platform_events();
DROP FUNCTION IF EXISTS publish_job_run_platform_events();
DROP FUNCTION IF EXISTS publish_issue_platform_events();
DROP FUNCTION IF EXISTS publish_product_overdue_platform_events();
DROP FUNCTION IF EXISTS publish_product_customer_platform_events();
DROP FUNCTION IF EXISTS platform_event_scope_environment(uuid, text);
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments') $$;
-- +goose StatementEnd
RESET lock_timeout;

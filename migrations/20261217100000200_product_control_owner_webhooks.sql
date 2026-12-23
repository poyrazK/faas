-- filename: 20261217100000200_product_control_owner_webhooks.sql
-- migration-compat: expand

-- ADR-20261217075549: Product Control events reach the product app's
-- webhooks that name them, and the account's bus as gregale.product, in the
-- transaction of the change. publish_product_event does both, with the bus
-- event's id as each delivery's source_event_id. Data is IDs and small
-- facts only: no names, emails, key names or reasons a person wrote.
--
-- No transaction: each statement commits on its own, so no step holds locks
-- on more than one existing table (migration-lint lock-fanout). Every step
-- is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_event(p_account uuid, p_app uuid, p_type text, p_data jsonb) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    event_id uuid := gen_random_uuid();
    payload jsonb := jsonb_strip_nulls(p_data);
BEGIN
    INSERT INTO events (actor, kind, subject, data, at)
    VALUES ('platform', 'event.published', p_account,
            jsonb_build_object(
                'specversion', '1.0',
                'id', event_id::text,
                'source', 'gregale.product',
                'type', p_type,
                'time', now(),
                'datacontenttype', 'application/json',
                'accountid', p_account::text,
                'producer', 'app:' || p_app::text)
            || jsonb_build_object('data', payload),
            now());
    -- Only a webhook that names the event receives it: a webhook with no
    -- filter does not (ADR-20261217075549).
    INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
    SELECT w.id, w.app_id, w.account_id, p_type, payload, event_id
      FROM app_webhooks w
     WHERE w.account_id = p_account AND w.app_id = p_app AND w.scope = 'app' AND w.enabled
       AND p_type = ANY(w.event_filter)
    ON CONFLICT DO NOTHING;
END;
$$;
-- +goose StatementEnd

-- Customer lifecycle: as 20261208145126200, through publish_product_event.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_customer_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    base jsonb := jsonb_build_object('app_id', NEW.app_id, 'tenant_id', NEW.tenant_id);
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.customer.created',
            base || jsonb_build_object('plan', NEW.plan, 'revision', NEW.revision,
                                       'trial', NEW.trial_ends_at IS NOT NULL));
        RETURN NULL;
    END IF;
    IF OLD.trial_resolved_at IS NULL AND NEW.trial_resolved_at IS NOT NULL THEN
        IF NEW.plan IS DISTINCT FROM OLD.plan THEN
            PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.customer.trial_fell_back',
                base || jsonb_build_object('plan', NEW.plan, 'previous_plan', OLD.plan));
        ELSE
            PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.customer.trial_converted',
                base || jsonb_build_object('plan', NEW.plan));
        END IF;
    ELSIF NEW.plan IS DISTINCT FROM OLD.plan OR NEW.revision IS DISTINCT FROM OLD.revision THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.customer.plan_changed',
            base || jsonb_build_object('plan', NEW.plan, 'previous_plan', OLD.plan, 'revision', NEW.revision));
    END IF;
    IF (OLD.payment_method_at IS NULL) <> (NEW.payment_method_at IS NULL) THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id,
            CASE WHEN NEW.payment_method_at IS NULL THEN 'product.customer.payment_method_removed'
                 ELSE 'product.customer.payment_method_saved' END, base);
    END IF;
    IF NEW.suspended IS DISTINCT FROM OLD.suspended THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id,
            CASE WHEN NEW.suspended THEN 'product.customer.suspended' ELSE 'product.customer.unsuspended' END,
            base);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_overdue_platform_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.customer.overdue_blocked',
            jsonb_build_object('app_id', NEW.app_id, 'tenant_id', NEW.tenant_id,
                               'document_id', NEW.document_id, 'due_at', NEW.due_at));
        RETURN NULL;
    END IF;
    -- A hold removed because its app or account is going away (a cascade
    -- or a purge) is no payment: only a lift on a live app is an event.
    IF NOT EXISTS (SELECT 1 FROM apps a JOIN accounts ac ON ac.id = a.account_id
                    WHERE a.id = OLD.app_id AND a.status <> 'deleted' AND ac.status <> 'deleted_pending') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_product_event(OLD.account_id, OLD.app_id, 'product.customer.overdue_unblocked',
        jsonb_build_object('app_id', OLD.app_id, 'tenant_id', OLD.tenant_id, 'document_id', OLD.document_id));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- Runs: a receipt resolves once. The charge is before waivers and credits.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_receipt_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.resolved_state <> '' OR NEW.resolved_state = '' THEN
        RETURN NULL;
    END IF;
    PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.run.finished', jsonb_build_object(
        'app_id', NEW.app_id,
        'tenant_id', NEW.tenant_id,
        'operation_id', NEW.operation_id,
        'feature', NEW.feature,
        'plan', NEW.plan,
        'period', NEW.period,
        'outcome', NEW.resolved_state,
        'currency', NEW.currency,
        'charge_millicents', CASE WHEN NEW.resolved_state = 'succeeded'
                                  THEN NEW.unit_price_millicents + NEW.usage_amount_millicents ELSE 0 END,
        'units', CASE WHEN NEW.max_units > 0 THEN NEW.units END,
        'unit', NULLIF(NEW.usage_unit, ''),
        'customer_key_id', NEW.customer_key_id,
        'finished_at', NEW.resolved_at));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER product_control_receipts_platform_events
AFTER UPDATE OF resolved_state ON product_control_receipts
FOR EACH ROW EXECUTE FUNCTION publish_product_receipt_events();

-- Customer API keys: created or rotated, and revoked. Never the key's name.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_key_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    base jsonb := jsonb_build_object('app_id', NEW.app_id, 'tenant_id', NEW.tenant_id,
                                     'key_id', NEW.id, 'prefix', NEW.prefix);
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id,
            CASE WHEN NEW.replaces_key_id IS NULL THEN 'product.key.created' ELSE 'product.key.rotated' END,
            base || jsonb_build_object('permissions', to_jsonb(NEW.permissions),
                                       'features', to_jsonb(NEW.features),
                                       'expires_at', NEW.expires_at,
                                       'replaces_key_id', NEW.replaces_key_id));
        RETURN NULL;
    END IF;
    IF OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.key.revoked',
            base || jsonb_build_object('revoked_by', NEW.revoked_by, 'revoked_at', NEW.revoked_at));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER product_control_customer_keys_platform_events
AFTER INSERT OR UPDATE OF revoked_at ON product_control_customer_keys
FOR EACH ROW EXECUTE FUNCTION publish_product_key_events();

-- Billing documents: a statement or a credit note. Never a credit's reason.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_document_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.kind = 'statement' THEN
        PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.statement.issued', jsonb_build_object(
            'app_id', NEW.app_id, 'tenant_id', NEW.tenant_id, 'statement_id', NEW.id,
            'period', NEW.period, 'currency', NEW.currency, 'amount_millicents', NEW.amount_millicents));
    ELSE
        PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.credit.issued', jsonb_build_object(
            'app_id', NEW.app_id, 'tenant_id', NEW.tenant_id, 'credit_id', NEW.id,
            'statement_id', NEW.statement_id, 'operation_id', NEW.operation_id, 'target', NEW.credit_target,
            'period', NEW.period, 'currency', NEW.currency, 'amount_millicents', NEW.amount_millicents));
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER product_control_billing_documents_platform_events
AFTER INSERT ON product_control_billing_documents
FOR EACH ROW EXECUTE FUNCTION publish_product_document_events();

-- Caps: the first refusal of a month (20261217100000100).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_product_cap_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM publish_product_event(NEW.account_id, NEW.app_id, 'product.cap_reached', jsonb_build_object(
        'app_id', NEW.app_id, 'tenant_id', NEW.tenant_id, 'feature', NEW.feature, 'cap', NEW.kind,
        'limit', NEW.limit_value, 'period', NEW.period, 'customer_key_id', NEW.customer_key_id));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER product_control_cap_notices_platform_events
AFTER INSERT ON product_control_cap_notices
FOR EACH ROW EXECUTE FUNCTION publish_product_cap_events();
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS product_control_cap_notices_platform_events ON product_control_cap_notices;
DROP TRIGGER IF EXISTS product_control_billing_documents_platform_events ON product_control_billing_documents;
DROP TRIGGER IF EXISTS product_control_customer_keys_platform_events ON product_control_customer_keys;
DROP TRIGGER IF EXISTS product_control_receipts_platform_events ON product_control_receipts;
DROP FUNCTION IF EXISTS publish_product_cap_events();
DROP FUNCTION IF EXISTS publish_product_document_events();
DROP FUNCTION IF EXISTS publish_product_key_events();
DROP FUNCTION IF EXISTS publish_product_receipt_events();
-- The lifecycle functions go back to publish_platform_event.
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
DROP FUNCTION IF EXISTS publish_product_event(uuid, uuid, text, jsonb);
RESET lock_timeout;

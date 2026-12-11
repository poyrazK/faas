-- migration-compat: expand
-- filename: 20261211181908100_auth_customer_links.sql

-- ADR-20261209093623 slice 2: a Gregale Auth app's organizations become the
-- account's platform tenants. auth_customer_links records which Auth apps
-- link their organizations; auth_customer_orgs records what the linker did
-- with each organization the app announced (auth.organization.* events).
-- apid is the only writer of both. Older apid builds ignore the tables.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS auth_customer_links (
    app_id     uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Organization records outlive an unlink, so linking again resumes: the
-- tenants a link made stay its own, and every other tenant stays a conflict.
CREATE TABLE IF NOT EXISTS auth_customer_orgs (
    app_id             uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    org_id             uuid NOT NULL,
    account_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    -- The tenant the organization links to; empty while it could not link.
    platform_tenant_id uuid,
    slug               text NOT NULL,
    status             text NOT NULL,
    updated_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, org_id),
    CONSTRAINT auth_customer_orgs_slug_chk CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
    -- linked: the tenant follows the organization. conflict: a tenant the
    -- link did not make already uses the organization's ID as its external
    -- reference; it is never adopted.
    -- over_limit: the account is at its tenant limit. deleted: the
    -- organization was deleted and its tenant suspended.
    CONSTRAINT auth_customer_orgs_status_chk CHECK (status IN ('linked', 'conflict', 'over_limit', 'deleted')),
    CONSTRAINT auth_customer_orgs_tenant_chk CHECK ((status IN ('linked', 'deleted')) = (platform_tenant_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS auth_customer_orgs_tenant_idx
  ON auth_customer_orgs (platform_tenant_id) WHERE platform_tenant_id IS NOT NULL;

COMMENT ON TABLE auth_customer_links IS
  'Gregale Auth apps whose organizations become platform tenants (ADR-20261209093623).';
COMMENT ON TABLE auth_customer_orgs IS
  'Each linked Auth organization and the platform tenant it became (ADR-20261209093623).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS auth_customer_orgs;
DROP TABLE IF EXISTS auth_customer_links;

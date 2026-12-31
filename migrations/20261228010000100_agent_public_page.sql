-- filename: 20261228010000100_agent_public_page.sql
-- migration-compat: expand
-- ADR-20261227203000 slice 1: a seller's page that strangers can sign up on.
-- apid writes all of it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- The page is public while signup_plan_id is set: the plan new customers start
-- on, whose agents the page lists. Deleting the plan makes it private.
CREATE TABLE IF NOT EXISTS agent_public_pages (
    account_id       uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    slug             text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9]([a-z0-9-]{1,38}[a-z0-9])$'),
    signup_plan_id   uuid REFERENCES platform_tenant_plans(id) ON DELETE SET NULL,
    signups_per_day  integer NOT NULL CHECK (signups_per_day BETWEEN 1 AND 1000),
    auth_app         text CHECK (octet_length(auth_app) BETWEEN 1 AND 63),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- A link that signs an address up or in. It is emailed to the address, or given
-- to a browser whose address the seller's Auth app vouched for (emailed is
-- false). The row outlives its use for a day, because the limits on emails count
-- rows. new_customer: the address had no login when the link was made. The
-- mailbox is the address without its +tag.
CREATE TABLE IF NOT EXISTS agent_signup_links (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    email           text NOT NULL CHECK (octet_length(email) BETWEEN 3 AND 254),
    subject_sha256  text NOT NULL CHECK (subject_sha256 ~ '^[0-9a-f]{64}$'),
    mailbox_sha256  text NOT NULL CHECK (mailbox_sha256 ~ '^[0-9a-f]{64}$'),
    new_customer    boolean NOT NULL,
    emailed         boolean NOT NULL,
    link_sha256     text NOT NULL UNIQUE CHECK (link_sha256 ~ '^[0-9a-f]{64}$'),
    expires_at      timestamptz NOT NULL,
    used_at         timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_signup_links_account_idx ON agent_signup_links (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_signup_links_created_idx ON agent_signup_links (created_at);

-- The address that may sign in as a tenant, and its mailbox, which may have one
-- customer. Only their hashes are kept.
CREATE TABLE IF NOT EXISTS agent_customer_logins (
    account_id      uuid NOT NULL,
    subject_sha256  text NOT NULL CHECK (subject_sha256 ~ '^[0-9a-f]{64}$'),
    mailbox_sha256  text NOT NULL CHECK (mailbox_sha256 ~ '^[0-9a-f]{64}$'),
    tenant_id       uuid NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, subject_sha256),
    CONSTRAINT agent_customer_logins_mailbox_key UNIQUE (account_id, mailbox_sha256),
    CONSTRAINT agent_customer_logins_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_customer_logins_tenant_idx ON agent_customer_logins (account_id, tenant_id);
CREATE INDEX IF NOT EXISTS agent_customer_logins_created_idx ON agent_customer_logins (account_id, created_at);

-- What a tenant that signed up by itself may spend. A tenant without a row was
-- created by the seller and is not held to this. stripe_customer is the customer
-- made in the seller's Stripe when the tenant asked to save a card.
CREATE TABLE IF NOT EXISTS agent_customer_standing (
    tenant_id   uuid PRIMARY KEY,
    account_id  uuid NOT NULL,
    state       text NOT NULL DEFAULT 'trial' CHECK (state IN ('trial', 'card', 'approved', 'held')),
    stripe_customer text CHECK (stripe_customer ~ '^cus_[A-Za-z0-9]{1,250}$'),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_customer_standing_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_customer_standing;
DROP TABLE IF EXISTS agent_customer_logins;
DROP TABLE IF EXISTS agent_signup_links;
DROP TABLE IF EXISTS agent_public_pages;

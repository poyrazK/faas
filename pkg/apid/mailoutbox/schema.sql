-- Minimal projections of platform-owned and maild-owned read dependencies.
-- This is sqlc input, not an independently applied account migration.
CREATE TABLE accounts (id uuid PRIMARY KEY,email text NOT NULL,status text NOT NULL,plan text NOT NULL DEFAULT 'free',provider_customer_id text,stripe_subscription_item text,last_quota_warning_at timestamptz,deletion_requested_at timestamptz,email_verified_at timestamptz,abuse_hold_at timestamptz,mfa_enrolled_at timestamptz,mfa_recovery_codes_hash bytea[],mfa_secret_encrypted bytea,mfa_required boolean NOT NULL DEFAULT false,past_due_at timestamptz,suspended_reason text,deletion_includes_managed_postgres boolean NOT NULL DEFAULT false);
ALTER TABLE accounts ADD COLUMN mfa_totp_last_step bigint;
CREATE TABLE resource_namespaces (id uuid PRIMARY KEY);
CREATE TABLE managed_postgres_databases (id uuid PRIMARY KEY);
CREATE TABLE email_verification_tokens(token_hash bytea PRIMARY KEY,account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,expires_at timestamptz NOT NULL,consumed_at timestamptz,created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE account_passwords(account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,hash text NOT NULL,updated_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE login_tokens(token_hash bytea PRIMARY KEY,account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,expires_at timestamptz NOT NULL,consumed_at timestamptz);
CREATE TABLE sessions(id uuid PRIMARY KEY,account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,revoked_at timestamptz);
CREATE TABLE api_keys(id uuid PRIMARY KEY,account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE);
CREATE TABLE mfa_disable_requests(token_hash bytea PRIMARY KEY,account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,requested_at timestamptz NOT NULL,consumed_at timestamptz);
CREATE TABLE orgs(id uuid PRIMARY KEY,personal_org boolean NOT NULL DEFAULT false,personal_owner_account_id uuid,status text NOT NULL DEFAULT 'active',plan text NOT NULL DEFAULT 'free',provider_customer_id text,stripe_subscription_item text,updated_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE billing_identities(account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,provider text NOT NULL,customer_id text NOT NULL,subscription_id text NOT NULL DEFAULT '',billing_from timestamptz NOT NULL DEFAULT now(),updated_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(account_id,provider),UNIQUE(provider,customer_id));
CREATE TABLE apps(id uuid PRIMARY KEY,account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,streaming_enabled boolean NOT NULL DEFAULT false,slug text NOT NULL DEFAULT 'test-app',status text NOT NULL DEFAULT 'active',org_id uuid,project_id uuid,last_deploy_failed_email_at timestamptz);
CREATE TABLE deployments(id uuid PRIMARY KEY,app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,status text NOT NULL DEFAULT 'pending',scope text NOT NULL DEFAULT 'default',deployed_by_user_id uuid REFERENCES accounts(id) ON DELETE SET NULL,deleted_at timestamptz,created_at timestamptz NOT NULL DEFAULT now(),error_code text,error text,error_hint text,error_why text,error_fix text);
CREATE TABLE org_memberships(org_id uuid NOT NULL,account_id uuid NOT NULL,role text NOT NULL,removed_at timestamptz,PRIMARY KEY(org_id,account_id));
CREATE TABLE mail_suppressions (email text NOT NULL,expires_at timestamptz);
CREATE TABLE internal_mail_recovery_state (namespace text PRIMARY KEY,recovery_id uuid NOT NULL,held boolean NOT NULL);

CREATE TABLE internal_mail_messages (id uuid PRIMARY KEY,namespace text NOT NULL,producer_id text NOT NULL,idempotency_key text NOT NULL,sender_address text NOT NULL,created_at timestamptz NOT NULL,send_at timestamptz,expires_at timestamptz);
CREATE TABLE internal_mail_recipients (id uuid PRIMARY KEY,namespace text NOT NULL,message_id uuid NOT NULL);

CREATE TABLE usage_minutes(account_id uuid NOT NULL,minute timestamptz NOT NULL,mb_seconds bigint NOT NULL);
CREATE TABLE agents(id uuid PRIMARY KEY,account_id uuid NOT NULL,name text NOT NULL);
CREATE TABLE agent_runs(id uuid PRIMARY KEY,account_id uuid NOT NULL,agent_id uuid NOT NULL REFERENCES agents(id) ON DELETE CASCADE);
CREATE TABLE agent_deliveries(id uuid PRIMARY KEY DEFAULT gen_random_uuid(),account_id uuid NOT NULL,run_id uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,destination text NOT NULL,state text NOT NULL DEFAULT 'pending',body text NOT NULL DEFAULT '',body_truncated boolean NOT NULL DEFAULT false,created_at timestamptz NOT NULL DEFAULT now(),deadline_at timestamptz NOT NULL DEFAULT now()+interval '15 minutes');
CREATE TABLE scenario_test_action_policies(app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE);

-- apid owns this durable notification intent and handoff state. maild has
-- metadata-only read access through its existing private operator routes.
CREATE TABLE IF NOT EXISTS platform_mail_producer_outbox (
    id uuid PRIMARY KEY CHECK (id<>'00000000-0000-0000-0000-000000000000'::uuid),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    namespace text NOT NULL CHECK (namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    producer_id text NOT NULL CHECK (producer_id ~ '^[a-z][a-z0-9_-]{0,31}$'),
    from_address text NOT NULL CHECK (length(from_address) BETWEEN 3 AND 1024),
    recipient_address text NOT NULL CHECK (length(recipient_address)<=254 AND position(chr(10) in recipient_address)=0 AND position(chr(13) in recipient_address)=0),
    template text NOT NULL CHECK (template='account_deletion_pending'),
    template_version integer NOT NULL CHECK (template_version=1),
    deletion_requested_at timestamptz NOT NULL CHECK (isfinite(deletion_requested_at)),
    restore_until timestamptz NOT NULL CHECK (isfinite(restore_until) AND restore_until>deletion_requested_at),
    expires_at timestamptz NOT NULL CHECK (isfinite(expires_at) AND expires_at>deletion_requested_at),
    recovery_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000'::uuid,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','claimed','admitted','failed','expired','cancelled','suppressed')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts>=0),
    next_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(next_attempt_at)),
    lease_id uuid,
    lease_until timestamptz,
    code text NOT NULL DEFAULT '' CHECK (code IN ('','maild_unavailable','maild_rejected','attempt_limit','notification_expired','account_changed','platform_suppressed')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(created_at)),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(updated_at)),
    UNIQUE(account_id,template,deletion_requested_at),
    CHECK ((state='claimed')=(lease_id IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK (lease_until IS NULL OR isfinite(lease_until)),
    CHECK ((state IN ('queued','claimed'))=(recipient_address<>''))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_ready_idx
    ON platform_mail_producer_outbox(namespace,producer_id,next_attempt_at,id) WHERE state IN ('queued','claimed');

ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 1 CHECK (revision>0);

-- Only apid writes acknowledgement and its audit. Opaque intent/message IDs
-- survive account erasure; no recipient, body, replay key or credential is kept.
CREATE TABLE IF NOT EXISTS platform_mail_outbox_reconciliations (
    namespace text NOT NULL CHECK (namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    request_id uuid NOT NULL CHECK (request_id<>'00000000-0000-0000-0000-000000000000'::uuid),
    intent_id uuid NOT NULL CHECK (intent_id<>'00000000-0000-0000-0000-000000000000'::uuid),
    message_id uuid NOT NULL CHECK (message_id<>'00000000-0000-0000-0000-000000000000'::uuid),
    recovery_id uuid NOT NULL,
    expected_revision bigint NOT NULL CHECK (expected_revision>0),
    resulting_revision bigint NOT NULL CHECK (resulting_revision=expected_revision+1),
    previous_state text NOT NULL CHECK (previous_state IN ('queued','claimed','failed','expired')),
    actor text NOT NULL CHECK (actor ~ '^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,127}$'),
    reason text NOT NULL CHECK (reason ~ '^[a-z][a-z0-9_]{0,63}$'),
    evidence text NOT NULL CHECK (evidence ~ '^[a-zA-Z0-9][a-zA-Z0-9:/._-]{0,255}$'),
    request_hash bytea NOT NULL CHECK (octet_length(request_hash)=32),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(created_at)),
    PRIMARY KEY (namespace,request_id),
    UNIQUE(namespace,intent_id)
);

SET LOCAL lock_timeout = '5s';
-- apid binds new private-outbox tokens to the address observed at issuance.
-- Empty preserves the existing legacy hash-only token behavior.
ALTER TABLE email_verification_tokens ADD COLUMN IF NOT EXISTS email_address text NOT NULL DEFAULT ''
    CHECK (length(email_address)<=254 AND position(chr(10) in email_address)=0 AND position(chr(13) in email_address)=0);

ALTER TABLE platform_mail_producer_outbox
    ALTER COLUMN deletion_requested_at DROP NOT NULL,
    ALTER COLUMN restore_until DROP NOT NULL,
    ADD COLUMN IF NOT EXISTS verification_token_hash bytea,
    ADD COLUMN IF NOT EXISTS sealed_verification bytea NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verification_key_id text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verification_origin text NOT NULL DEFAULT '';
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_code_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_code_check
    CHECK (code IN ('','maild_unavailable','maild_rejected','attempt_limit','notification_expired','account_changed','platform_suppressed','token_unavailable','payload_unavailable'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template='email_verification' AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_verification_keys_idx
    ON platform_mail_producer_outbox(namespace,verification_key_id) WHERE template='email_verification' AND state IN ('queued','claimed');

ALTER TABLE platform_mail_outbox_reconciliations ADD COLUMN IF NOT EXISTS template text NOT NULL DEFAULT 'account_deletion_pending'
    CHECK (template IN ('account_deletion_pending','email_verification'));

SET LOCAL lock_timeout = '5s';
-- Only apid writes passwords. Account-first password writes advance this
-- revision atomically, invalidating every reset issued for an older credential.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS password_reset_revision bigint NOT NULL DEFAULT 1 CHECK (password_reset_revision>0);
CREATE TABLE IF NOT EXISTS password_reset_tokens (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash)=32),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    email_address text NOT NULL CHECK (length(email_address) BETWEEN 3 AND 254 AND email_address=lower(email_address)
        AND position(chr(10) in email_address)=0 AND position(chr(13) in email_address)=0),
    password_revision bigint NOT NULL CHECK (password_revision>0),
    namespace text NOT NULL CHECK (namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    recovery_id uuid NOT NULL,
    expires_at timestamptz NOT NULL CHECK (isfinite(expires_at)),
    consumed_at timestamptz CHECK (consumed_at IS NULL OR isfinite(consumed_at)),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(created_at) AND expires_at>created_at)
);
CREATE INDEX IF NOT EXISTS password_reset_tokens_expiry_idx ON password_reset_tokens(expires_at,token_hash);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_reset_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,verification_key_id)
    WHERE template='password_reset' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset'));

-- Purpose-specific sign-in credentials never enter login_tokens or reset tokens.
-- password_reset_revision is the shared password mutation counter, including
-- writes while every mail flag is off. Verification state is bound separately.
CREATE TABLE IF NOT EXISTS magic_link_tokens (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash)=32),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    email_address text NOT NULL CHECK (length(email_address) BETWEEN 3 AND 254 AND email_address=lower(email_address)
        AND position(chr(10) in email_address)=0 AND position(chr(13) in email_address)=0),
    password_revision bigint NOT NULL CHECK (password_revision>0),
    email_verified_at timestamptz CHECK (email_verified_at IS NULL OR isfinite(email_verified_at)),
    namespace text NOT NULL CHECK (namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    recovery_id uuid NOT NULL,
    expires_at timestamptz NOT NULL CHECK (isfinite(expires_at)),
    consumed_at timestamptz CHECK (consumed_at IS NULL OR isfinite(consumed_at)),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(created_at) AND expires_at>created_at)
);
CREATE INDEX IF NOT EXISTS magic_link_tokens_expiry_idx ON magic_link_tokens(expires_at,token_hash);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_magic_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,verification_key_id)
    WHERE template='magic_link' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link'));

-- The payload holds only the event time and remaining-code count. Recovery
-- codes, their hashes and TOTP secrets never enter notification intent.
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS sealed_security_alert bytea NOT NULL DEFAULT '';
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS security_alert_key_id text NOT NULL DEFAULT '';
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template='mfa_recovery_used' AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template<>'mfa_recovery_used' AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template='mfa_recovery_used' AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_mfa_alert_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='mfa_recovery_used' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used'));

SET LOCAL lock_timeout = '5s';
-- MFA enrollment/secret/policy mutations advance this counter even with mail
-- flags off. Recovery-code burns do not change the enrolled factor.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS mfa_revision bigint NOT NULL DEFAULT 1 CHECK (mfa_revision>0);
CREATE TABLE IF NOT EXISTS mfa_disable_tokens (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash)=32),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    email_address text NOT NULL CHECK (length(email_address) BETWEEN 3 AND 254 AND email_address=lower(email_address)
        AND position(chr(10) in email_address)=0 AND position(chr(13) in email_address)=0),
    password_revision bigint NOT NULL CHECK (password_revision>0),
    mfa_revision bigint NOT NULL CHECK (mfa_revision>0),
    mfa_enrolled_at timestamptz NOT NULL CHECK (isfinite(mfa_enrolled_at)),
    namespace text NOT NULL CHECK (namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    recovery_id uuid NOT NULL,
    requested_at timestamptz NOT NULL CHECK (isfinite(requested_at)),
    ready_at timestamptz NOT NULL CHECK (isfinite(ready_at) AND ready_at=requested_at+interval '24 hours'),
    expires_at timestamptz NOT NULL CHECK (isfinite(expires_at) AND expires_at=ready_at+interval '24 hours'),
    consumed_at timestamptz CHECK (consumed_at IS NULL OR isfinite(consumed_at))
);
CREATE INDEX IF NOT EXISTS mfa_disable_tokens_expiry_idx ON mfa_disable_tokens(expires_at,token_hash);
CREATE INDEX IF NOT EXISTS mfa_disable_tokens_account_idx ON mfa_disable_tokens(account_id) WHERE consumed_at IS NULL;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template='mfa_recovery_used' AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_mfa_disable_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,verification_key_id)
    WHERE template='mfa_disable_request' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request'));

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_mfa_disabled_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='mfa_disabled' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled'));

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_password_changed_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='password_changed' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed'));

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_mfa_enabled_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='mfa_enabled' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled'));

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_payment_failed_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='payment_failed' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed'));
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS payment_past_due_at timestamptz;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_payment_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_payment_check CHECK (
    (template='payment_failed' AND payment_past_due_at IS NOT NULL AND isfinite(payment_past_due_at) AND expires_at>payment_past_due_at)
    OR (template<>'payment_failed' AND payment_past_due_at IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_payment_episode_idx
    ON platform_mail_producer_outbox(account_id,payment_past_due_at) WHERE template='payment_failed';
-- Permanent, minimal application receipts. Pruning them would let a provider
-- replay re-enter dunning after payment recovery. Account erasure cascades.
CREATE TABLE IF NOT EXISTS billing_payment_failure_receipts (
    provider text NOT NULL CHECK (provider IN ('stripe','paddle','polar')),
    event_id text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 256 AND position(chr(10) in event_id)=0 AND position(chr(13) in event_id)=0),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    event_type text NOT NULL CHECK (event_type IN ('payment_failed','subscription_past_due')),
    processed_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(processed_at)),
    PRIMARY KEY(provider,event_id)
);
CREATE INDEX IF NOT EXISTS billing_payment_failure_receipts_account_idx ON billing_payment_failure_receipts(account_id);

SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_account_restored_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='account_restored' AND state IN ('queued','claimed');
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored'));
-- Persisted confirmation bindings must remain invalidated by every account
-- lifecycle writer, including meterd, legacy billing and a flag rollback.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS billing_mail_revision bigint NOT NULL DEFAULT 1 CHECK (billing_mail_revision>0);
CREATE OR REPLACE FUNCTION advance_account_billing_mail_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status IS DISTINCT FROM OLD.status OR NEW.past_due_at IS DISTINCT FROM OLD.past_due_at
        OR NEW.deletion_requested_at IS DISTINCT FROM OLD.deletion_requested_at OR NEW.email IS DISTINCT FROM OLD.email THEN
        NEW.billing_mail_revision := OLD.billing_mail_revision+1;
    ELSE
        NEW.billing_mail_revision := OLD.billing_mail_revision;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS accounts_billing_mail_revision_guard ON accounts;
CREATE TRIGGER accounts_billing_mail_revision_guard
    BEFORE UPDATE OF status,past_due_at,deletion_requested_at,email,billing_mail_revision ON accounts
    FOR EACH ROW EXECUTE FUNCTION advance_account_billing_mail_revision();
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS account_restored_revision bigint;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_restored_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_restored_check CHECK (
    (template='account_restored' AND account_restored_revision IS NOT NULL AND account_restored_revision>0)
    OR (template<>'account_restored' AND account_restored_revision IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_restored_revision_idx
    ON platform_mail_producer_outbox(account_id,account_restored_revision) WHERE template='account_restored';
CREATE TABLE IF NOT EXISTS billing_payment_recovery_receipts (
    provider text NOT NULL CHECK (provider IN ('stripe','paddle','polar')),
    event_id text NOT NULL CHECK (length(event_id) BETWEEN 1 AND 256 AND position(chr(10) in event_id)=0 AND position(chr(13) in event_id)=0),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    processed_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(processed_at)),
    PRIMARY KEY(provider,event_id)
);
CREATE INDEX IF NOT EXISTS billing_payment_recovery_receipts_account_idx ON billing_payment_recovery_receipts(account_id);

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended'));
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS suspension_past_due_at timestamptz;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS account_suspended_revision bigint;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_suspended_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_suspended_check CHECK (
    (template='account_suspended' AND suspension_past_due_at IS NOT NULL AND isfinite(suspension_past_due_at)
        AND account_suspended_revision IS NOT NULL AND account_suspended_revision>0)
    OR (template<>'account_suspended' AND suspension_past_due_at IS NULL AND account_suspended_revision IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_suspended_period_idx
    ON platform_mail_producer_outbox(account_id,suspension_past_due_at) WHERE template='account_suspended';
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_account_suspended_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='account_suspended' AND state IN ('queued','claimed');
-- Private billing-command receipt, also retaining meterd's follow-up lease.
-- It carries no recipient, message body or encryption/decryption material.
CREATE TABLE IF NOT EXISTS billing_account_suspensions (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    past_due_at timestamptz NOT NULL CHECK(isfinite(past_due_at)),
    intent_id uuid NOT NULL UNIQUE REFERENCES platform_mail_producer_outbox(id) ON DELETE CASCADE,
    suspended_at timestamptz NOT NULL CHECK(isfinite(suspended_at)),
    billing_revision bigint NOT NULL CHECK(billing_revision>0),
    followup_completed_at timestamptz CHECK(followup_completed_at IS NULL OR isfinite(followup_completed_at)),
    lease_id uuid CHECK(lease_id IS NULL OR lease_id<>'00000000-0000-0000-0000-000000000000'::uuid),
    lease_until timestamptz CHECK(lease_until IS NULL OR isfinite(lease_until)),
    PRIMARY KEY(account_id,past_due_at),
    CHECK((lease_id IS NULL)=(lease_until IS NULL)),
    CHECK(followup_completed_at IS NULL OR lease_id IS NOT NULL)
);

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion'));
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS nonpayment_past_due_at timestamptz;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS nonpayment_deletion_revision bigint;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS nonpayment_deletion_at timestamptz;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_nonpayment_deletion_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_nonpayment_deletion_check CHECK (
    (template='nonpayment_deletion' AND nonpayment_past_due_at IS NOT NULL AND isfinite(nonpayment_past_due_at)
        AND nonpayment_deletion_at IS NOT NULL AND isfinite(nonpayment_deletion_at)
        AND nonpayment_deletion_revision IS NOT NULL AND nonpayment_deletion_revision>0)
    OR (template<>'nonpayment_deletion' AND nonpayment_past_due_at IS NULL AND nonpayment_deletion_revision IS NULL AND nonpayment_deletion_at IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_nonpayment_deletion_period_idx
    ON platform_mail_producer_outbox(account_id,nonpayment_past_due_at) WHERE template='nonpayment_deletion';
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_nonpayment_deletion_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='nonpayment_deletion' AND state IN ('queued','claimed');
-- Private non-payment deletion-command receipt, also retaining meterd's follow-up lease.
-- It carries no recipient, message body or encryption/decryption material.
CREATE TABLE IF NOT EXISTS billing_account_nonpayment_deletions (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    past_due_at timestamptz NOT NULL CHECK(isfinite(past_due_at)),
    intent_id uuid NOT NULL UNIQUE REFERENCES platform_mail_producer_outbox(id) ON DELETE CASCADE,
    deletion_requested_at timestamptz NOT NULL CHECK(isfinite(deletion_requested_at)),
    billing_revision bigint NOT NULL CHECK(billing_revision>0),
    followup_completed_at timestamptz CHECK(followup_completed_at IS NULL OR isfinite(followup_completed_at)),
    lease_id uuid CHECK(lease_id IS NULL OR lease_id<>'00000000-0000-0000-0000-000000000000'::uuid),
    lease_until timestamptz CHECK(lease_until IS NULL OR isfinite(lease_until)),
    PRIMARY KEY(account_id,past_due_at),
    CHECK((lease_id IS NULL)=(lease_until IS NULL)),
    CHECK(followup_completed_at IS NULL OR lease_id IS NOT NULL)
);

SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning'));
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS quota_mail_revision bigint NOT NULL DEFAULT 1 CHECK(quota_mail_revision>0);
CREATE OR REPLACE FUNCTION advance_account_quota_mail_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.plan IS DISTINCT FROM OLD.plan OR NEW.email IS DISTINCT FROM OLD.email
        OR NEW.status IS DISTINCT FROM OLD.status OR NEW.past_due_at IS DISTINCT FROM OLD.past_due_at
        OR NEW.deletion_requested_at IS DISTINCT FROM OLD.deletion_requested_at
        OR NEW.last_quota_warning_at IS DISTINCT FROM OLD.last_quota_warning_at THEN
        NEW.quota_mail_revision := OLD.quota_mail_revision+1;
    ELSE
        NEW.quota_mail_revision := OLD.quota_mail_revision;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS accounts_quota_mail_revision_guard ON accounts;
CREATE TRIGGER accounts_quota_mail_revision_guard
    BEFORE UPDATE OF plan,email,status,past_due_at,deletion_requested_at,last_quota_warning_at,quota_mail_revision ON accounts
    FOR EACH ROW EXECUTE FUNCTION advance_account_quota_mail_revision();
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS quota_warning_day timestamptz;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS quota_warning_plan text;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS quota_warning_revision bigint;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_quota_warning_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_quota_warning_check CHECK (
    (template='quota_warning' AND quota_warning_day IS NOT NULL AND isfinite(quota_warning_day)
        AND quota_warning_day=(date_trunc('day',quota_warning_day AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
        AND quota_warning_plan IS NOT NULL AND quota_warning_plan IN ('hobby','pro','scale')
        AND quota_warning_revision IS NOT NULL AND quota_warning_revision>0)
    OR (template<>'quota_warning' AND quota_warning_day IS NULL AND quota_warning_plan IS NULL AND quota_warning_revision IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_quota_warning_day_idx
    ON platform_mail_producer_outbox(account_id,quota_warning_day) WHERE template='quota_warning';
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_quota_warning_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='quota_warning' AND state IN ('queued','claimed');
-- Business snapshot for meterd's notification retry, not a mail body or recipient.
CREATE TABLE IF NOT EXISTS billing_quota_warnings (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    warning_day timestamptz NOT NULL CHECK(isfinite(warning_day) AND warning_day=(date_trunc('day',warning_day AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')),
    intent_id uuid NOT NULL UNIQUE REFERENCES platform_mail_producer_outbox(id) ON DELETE CASCADE,
    observed_at timestamptz NOT NULL CHECK(isfinite(observed_at) AND observed_at>=warning_day AND observed_at<warning_day+interval '24 hours'),
    plan text NOT NULL CHECK(plan IN ('hobby','pro','scale')),
    used_mb_seconds bigint NOT NULL CHECK(used_mb_seconds>=0),
    quota_gb integer NOT NULL CHECK(quota_gb>0),
    quota_revision bigint NOT NULL CHECK(quota_revision>0),
    followup_completed_at timestamptz CHECK(followup_completed_at IS NULL OR isfinite(followup_completed_at)),
    lease_id uuid CHECK(lease_id IS NULL OR lease_id<>'00000000-0000-0000-0000-000000000000'::uuid),
    lease_until timestamptz CHECK(lease_until IS NULL OR isfinite(lease_until)),
    PRIMARY KEY(account_id,warning_day),
    CHECK((lease_id IS NULL)=(lease_until IS NULL)),
    CHECK(followup_completed_at IS NULL OR lease_id IS NOT NULL)
);

SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended'));
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS subscription_mail_revision bigint NOT NULL DEFAULT 1 CHECK(subscription_mail_revision>0);
CREATE OR REPLACE FUNCTION advance_account_subscription_mail_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.plan IS DISTINCT FROM OLD.plan OR NEW.email IS DISTINCT FROM OLD.email
        OR NEW.status IS DISTINCT FROM OLD.status OR NEW.past_due_at IS DISTINCT FROM OLD.past_due_at
        OR NEW.deletion_requested_at IS DISTINCT FROM OLD.deletion_requested_at
        OR NEW.provider_customer_id IS DISTINCT FROM OLD.provider_customer_id
        OR NEW.stripe_subscription_item IS DISTINCT FROM OLD.stripe_subscription_item
        OR NEW.subscription_mail_revision IS DISTINCT FROM OLD.subscription_mail_revision THEN
        NEW.subscription_mail_revision := OLD.subscription_mail_revision+1;
    ELSE
        NEW.subscription_mail_revision := OLD.subscription_mail_revision;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS accounts_subscription_mail_revision_guard ON accounts;
CREATE TRIGGER accounts_subscription_mail_revision_guard
    BEFORE UPDATE OF plan,email,status,past_due_at,deletion_requested_at,provider_customer_id,stripe_subscription_item,subscription_mail_revision ON accounts
    FOR EACH ROW EXECUTE FUNCTION advance_account_subscription_mail_revision();
-- All platform billing identity writers take the account lock first. This
-- trigger also fences direct identity edits, including delete/insert cycles.
CREATE OR REPLACE FUNCTION advance_billing_subscription_mail_revision() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE old_account uuid; new_account uuid;
BEGIN
    IF TG_OP='UPDATE' AND NEW.account_id=OLD.account_id AND NEW.provider=OLD.provider
        AND NEW.customer_id=OLD.customer_id AND NEW.subscription_id=OLD.subscription_id THEN
        RETURN NULL;
    END IF;
    IF TG_OP<>'INSERT' THEN old_account := OLD.account_id; END IF;
    IF TG_OP<>'DELETE' THEN new_account := NEW.account_id; END IF;
    UPDATE accounts SET subscription_mail_revision=subscription_mail_revision+1
        WHERE id=old_account OR id=new_account;
    RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS billing_identities_subscription_mail_revision_guard ON billing_identities;
CREATE TRIGGER billing_identities_subscription_mail_revision_guard
    AFTER INSERT OR UPDATE OR DELETE ON billing_identities
    FOR EACH ROW EXECUTE FUNCTION advance_billing_subscription_mail_revision();
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS subscription_ended_revision bigint;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_subscription_ended_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_subscription_ended_check CHECK (
    (template='subscription_ended' AND subscription_ended_revision IS NOT NULL AND subscription_ended_revision>0)
    OR (template<>'subscription_ended' AND subscription_ended_revision IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_subscription_ended_revision_idx
    ON platform_mail_producer_outbox(account_id,subscription_ended_revision) WHERE template='subscription_ended';
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_subscription_ended_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id)
    WHERE template='subscription_ended' AND state IN ('queued','claimed');
-- Permanent provider delivery proof; no raw customer/subscription handle.
CREATE TABLE IF NOT EXISTS billing_subscription_end_receipts (
    provider text NOT NULL CHECK(provider IN ('stripe','paddle','polar')),
    event_id text NOT NULL CHECK(length(event_id) BETWEEN 1 AND 256 AND position(chr(10) in event_id)=0 AND position(chr(13) in event_id)=0),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    customer_hash bytea NOT NULL CHECK(octet_length(customer_hash)=32),
    subscription_hash bytea NOT NULL CHECK(octet_length(subscription_hash)=32),
    processed_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK(isfinite(processed_at)),
    PRIMARY KEY(provider,event_id)
);
CREATE INDEX IF NOT EXISTS billing_subscription_end_receipts_account_idx ON billing_subscription_end_receipts(account_id);
-- Distinct provider deliveries for an already-ended subscription cannot apply
-- the transition again, including after a subscription/plan cycle.
CREATE TABLE IF NOT EXISTS billing_subscription_ends (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    provider text NOT NULL CHECK(provider IN ('stripe','paddle','polar')),
    subscription_hash bytea NOT NULL CHECK(octet_length(subscription_hash)=32),
    ended_at timestamptz NOT NULL CHECK(isfinite(ended_at)),
    from_plan text NOT NULL CHECK(from_plan IN ('free','hobby','pro','scale')),
    intent_id uuid UNIQUE REFERENCES platform_mail_producer_outbox(id) ON DELETE SET NULL,
    PRIMARY KEY(account_id,provider,subscription_hash)
);

SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed'));
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check CHECK (
    (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
    OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
        AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
            AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
            AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
        OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
            AND verification_key_id='' AND verification_origin='')))
);
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check CHECK (
    (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
    OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed') AND
        ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
        OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
);
ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;
ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed'));
-- Passive lifecycle metadata has no sender, credentials or queue dependency.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS deployment_mail_revision bigint NOT NULL DEFAULT 1 CHECK(deployment_mail_revision>0);
CREATE OR REPLACE FUNCTION advance_account_deployment_mail_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.email IS DISTINCT FROM OLD.email OR NEW.status IS DISTINCT FROM OLD.status
        OR NEW.deletion_requested_at IS DISTINCT FROM OLD.deletion_requested_at
        OR NEW.deployment_mail_revision IS DISTINCT FROM OLD.deployment_mail_revision THEN
        NEW.deployment_mail_revision := OLD.deployment_mail_revision+1;
    ELSE NEW.deployment_mail_revision := OLD.deployment_mail_revision;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS accounts_deployment_mail_revision_guard ON accounts;
CREATE TRIGGER accounts_deployment_mail_revision_guard
    BEFORE UPDATE OF email,status,deletion_requested_at,deployment_mail_revision ON accounts
    FOR EACH ROW EXECUTE FUNCTION advance_account_deployment_mail_revision();
ALTER TABLE apps ADD COLUMN IF NOT EXISTS deployment_mail_revision bigint NOT NULL DEFAULT 1 CHECK(deployment_mail_revision>0);
CREATE OR REPLACE FUNCTION advance_app_deployment_mail_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.account_id IS DISTINCT FROM OLD.account_id OR NEW.org_id IS DISTINCT FROM OLD.org_id
        OR NEW.project_id IS DISTINCT FROM OLD.project_id OR NEW.slug IS DISTINCT FROM OLD.slug
        OR NEW.status IS DISTINCT FROM OLD.status OR NEW.deployment_mail_revision IS DISTINCT FROM OLD.deployment_mail_revision THEN
        NEW.deployment_mail_revision := OLD.deployment_mail_revision+1;
    ELSE NEW.deployment_mail_revision := OLD.deployment_mail_revision;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS apps_deployment_mail_revision_guard ON apps;
CREATE TRIGGER apps_deployment_mail_revision_guard
    BEFORE UPDATE OF account_id,org_id,project_id,slug,status,deployment_mail_revision ON apps
    FOR EACH ROW EXECUTE FUNCTION advance_app_deployment_mail_revision();
-- A separate row avoids deployment -> app/account lock inversions. Mail
-- readers hold this fence but never lock deployment rows. Scope is authoritative.
CREATE TABLE IF NOT EXISTS platform_mail_deployment_fences (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    scope text NOT NULL CHECK(scope ~ '^[a-z0-9]([a-z0-9-]{1,38})[a-z0-9]$'),
    revision bigint NOT NULL DEFAULT 1 CHECK(revision>0),
    success_revision bigint NOT NULL DEFAULT 0 CHECK(success_revision>=0),
    PRIMARY KEY(app_id,scope)
);
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS mail_failure_revision bigint NOT NULL DEFAULT 1 CHECK(mail_failure_revision>0);
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS mail_failed_at timestamptz CHECK(mail_failed_at IS NULL OR isfinite(mail_failed_at));
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS mail_failure_account_id uuid;
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS mail_failure_account_revision bigint CHECK(mail_failure_account_revision IS NULL OR mail_failure_account_revision>0);
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS mail_failure_app_revision bigint CHECK(mail_failure_app_revision IS NULL OR mail_failure_app_revision>0);
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS mail_failure_success_revision bigint CHECK(mail_failure_success_revision IS NULL OR mail_failure_success_revision>=0);
CREATE OR REPLACE FUNCTION stamp_deployment_mail_failure() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE success bigint; recipient uuid; app_revision bigint; account_revision bigint; became_live boolean; became_failed boolean;
BEGIN
    IF TG_OP='DELETE' THEN
        UPDATE platform_mail_deployment_fences SET revision=revision+1 WHERE app_id=OLD.app_id AND scope=OLD.scope;
        RETURN OLD;
    END IF;
    -- Acquire the ordinary parent FK key-share before the scope fence on
    -- insert/reassignment. Capturers use NO KEY UPDATE for the cooldown,
    -- which is compatible with this lock and avoids a parent/fence cycle.
    IF TG_OP='INSERT' THEN
        PERFORM 1 FROM apps WHERE id=NEW.app_id FOR KEY SHARE;
    ELSIF NEW.app_id<>OLD.app_id THEN
        PERFORM 1 FROM apps WHERE id=NEW.app_id FOR KEY SHARE;
    END IF;
    IF TG_OP='UPDATE' THEN
        NEW.mail_failed_at := OLD.mail_failed_at;
        NEW.mail_failure_account_id := OLD.mail_failure_account_id;
        NEW.mail_failure_account_revision := OLD.mail_failure_account_revision;
        NEW.mail_failure_app_revision := OLD.mail_failure_app_revision;
        NEW.mail_failure_success_revision := OLD.mail_failure_success_revision;
        IF NEW.status IS NOT DISTINCT FROM OLD.status AND NEW.app_id=OLD.app_id AND NEW.scope=OLD.scope
            AND NEW.deployed_by_user_id IS NOT DISTINCT FROM OLD.deployed_by_user_id
            AND NEW.deleted_at IS NOT DISTINCT FROM OLD.deleted_at
            AND NEW.mail_failure_revision=OLD.mail_failure_revision THEN RETURN NEW;
        END IF;
        NEW.mail_failure_revision := OLD.mail_failure_revision+1;
        -- Ordered fences for the exceptional app/scope reassignment path.
        PERFORM 1 FROM platform_mail_deployment_fences
            WHERE (app_id=OLD.app_id AND scope=OLD.scope) OR (app_id=NEW.app_id AND scope=NEW.scope)
            ORDER BY app_id,scope FOR UPDATE;
        IF NEW.app_id<>OLD.app_id OR NEW.scope<>OLD.scope THEN
            UPDATE platform_mail_deployment_fences SET revision=revision+1 WHERE app_id=OLD.app_id AND scope=OLD.scope;
        END IF;
        became_live := NEW.status='live' AND (OLD.status<>'live' OR NEW.app_id<>OLD.app_id OR NEW.scope<>OLD.scope);
        became_failed := NEW.status='failed' AND OLD.status<>'failed';
    ELSE
        NEW.mail_failure_revision := 1;
        NEW.mail_failed_at := NULL; NEW.mail_failure_account_id := NULL;
        NEW.mail_failure_account_revision := NULL; NEW.mail_failure_app_revision := NULL; NEW.mail_failure_success_revision := NULL;
        became_live := NEW.status='live'; became_failed := NEW.status='failed';
    END IF;
    INSERT INTO platform_mail_deployment_fences(app_id,scope,success_revision)
        VALUES(NEW.app_id,NEW.scope,CASE WHEN became_live THEN 1 ELSE 0 END)
        ON CONFLICT(app_id,scope) DO UPDATE SET revision=platform_mail_deployment_fences.revision+1,
            success_revision=platform_mail_deployment_fences.success_revision+CASE WHEN became_live THEN 1 ELSE 0 END
        RETURNING success_revision INTO success;
    IF became_failed THEN
        SELECT coalesce(NEW.deployed_by_user_id,a.account_id),a.deployment_mail_revision
            INTO recipient,app_revision FROM apps a WHERE a.id=NEW.app_id;
        SELECT deployment_mail_revision INTO account_revision FROM accounts WHERE id=recipient;
        NEW.mail_failed_at := clock_timestamp(); NEW.mail_failure_account_id := recipient;
        NEW.mail_failure_account_revision := account_revision; NEW.mail_failure_app_revision := app_revision;
        NEW.mail_failure_success_revision := success;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS deployments_mail_failure_guard ON deployments;
CREATE TRIGGER deployments_mail_failure_guard
    BEFORE INSERT OR DELETE OR UPDATE OF status,app_id,scope,deployed_by_user_id,deleted_at,mail_failure_revision,mail_failed_at,
        mail_failure_account_id,mail_failure_account_revision,mail_failure_app_revision,mail_failure_success_revision ON deployments
    FOR EACH ROW EXECUTE FUNCTION stamp_deployment_mail_failure();
-- The pending-failure index is built concurrently by the following index migration.
CREATE TABLE IF NOT EXISTS platform_mail_deployment_capture (
    namespace text NOT NULL CHECK(namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    producer_id text NOT NULL CHECK(producer_id ~ '^[a-z][a-z0-9_-]{0,31}$'),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK(isfinite(started_at)),
    recovery_id uuid NOT NULL,
    PRIMARY KEY(namespace,producer_id)
);
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_id uuid;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_app_id uuid;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_scope text;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_revision bigint;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_account_revision bigint;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_app_revision bigint;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_success_revision bigint;
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS deployment_failure_at timestamptz;
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_deployment_failure_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_deployment_failure_check CHECK (
    (template='deployment_failed' AND deployment_failure_id IS NOT NULL AND deployment_failure_app_id IS NOT NULL
        AND deployment_failure_scope IS NOT NULL AND deployment_failure_scope ~ '^[a-z0-9]([a-z0-9-]{1,38})[a-z0-9]$'
        AND deployment_failure_revision IS NOT NULL AND deployment_failure_revision>0
        AND deployment_failure_account_revision IS NOT NULL AND deployment_failure_account_revision>0
        AND deployment_failure_app_revision IS NOT NULL AND deployment_failure_app_revision>0
        AND deployment_failure_success_revision IS NOT NULL AND deployment_failure_success_revision>=0
        AND deployment_failure_at IS NOT NULL AND isfinite(deployment_failure_at))
    OR (template<>'deployment_failed' AND deployment_failure_id IS NULL AND deployment_failure_app_id IS NULL
        AND deployment_failure_scope IS NULL AND deployment_failure_revision IS NULL AND deployment_failure_account_revision IS NULL
        AND deployment_failure_app_revision IS NULL AND deployment_failure_success_revision IS NULL AND deployment_failure_at IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS platform_mail_producer_outbox_deployment_failure_idx
    ON platform_mail_producer_outbox(deployment_failure_id,deployment_failure_revision) WHERE template='deployment_failed';
CREATE INDEX IF NOT EXISTS platform_mail_producer_outbox_deployment_failure_keys_idx
    ON platform_mail_producer_outbox(namespace,producer_id,security_alert_key_id) WHERE template='deployment_failed' AND state IN ('queued','claimed');
-- Durable skip receipts ensure cooldown-suppressed failures never reappear.
-- Account erasure cascades; no address, error text or logs are copied here.
CREATE TABLE IF NOT EXISTS platform_mail_deployment_observations (
    deployment_id uuid NOT NULL,
    failure_revision bigint NOT NULL CHECK(failure_revision>0),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    disposition text NOT NULL CHECK(disposition IN ('queued','cooldown','stale','unavailable','expired')),
    intent_id uuid UNIQUE REFERENCES platform_mail_producer_outbox(id) ON DELETE SET NULL,
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK(isfinite(observed_at)),
    PRIMARY KEY(deployment_id,failure_revision),
    CHECK(disposition='queued' OR intent_id IS NULL)
);
CREATE INDEX IF NOT EXISTS platform_mail_deployment_observations_account_idx ON platform_mail_deployment_observations(account_id);

SET LOCAL lock_timeout = '5s';
ALTER TABLE platform_mail_deployment_fences DROP CONSTRAINT platform_mail_deployment_fences_scope_check;
ALTER TABLE platform_mail_deployment_fences ADD CONSTRAINT platform_mail_deployment_fences_scope_check
    CHECK(scope ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$');
ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT platform_mail_producer_outbox_deployment_failure_check;
ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_deployment_failure_check CHECK (
    (template='deployment_failed' AND deployment_failure_id IS NOT NULL AND deployment_failure_app_id IS NOT NULL
        AND deployment_failure_scope IS NOT NULL AND deployment_failure_scope ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$'
        AND deployment_failure_revision IS NOT NULL AND deployment_failure_revision>0
        AND deployment_failure_account_revision IS NOT NULL AND deployment_failure_account_revision>0
        AND deployment_failure_app_revision IS NOT NULL AND deployment_failure_app_revision>0
        AND deployment_failure_success_revision IS NOT NULL AND deployment_failure_success_revision>=0
        AND deployment_failure_at IS NOT NULL AND isfinite(deployment_failure_at))
    OR (template<>'deployment_failed' AND deployment_failure_id IS NULL AND deployment_failure_app_id IS NULL
        AND deployment_failure_scope IS NULL AND deployment_failure_revision IS NULL AND deployment_failure_account_revision IS NULL
        AND deployment_failure_app_revision IS NULL AND deployment_failure_success_revision IS NULL AND deployment_failure_at IS NULL)
);


SET lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_cap_events (
    subject_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL
        CHECK (period_start = (date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')),
    threshold text NOT NULL CHECK (threshold IN ('warning', 'allowance', 'ceiling_warning', 'suspended')),
    reached_at timestamptz NOT NULL CHECK (isfinite(reached_at) AND reached_at >= period_start),
    used_unit_seconds bigint NOT NULL CHECK (used_unit_seconds >= 0),
    allowance_unit_seconds bigint NOT NULL CHECK (allowance_unit_seconds > 0),
    ceiling_unit_seconds bigint NOT NULL CHECK (ceiling_unit_seconds >= allowance_unit_seconds),
    overage_enabled boolean NOT NULL,
    mail_intent_id uuid,
    PRIMARY KEY (subject_id, period_start, threshold)
);
COMMENT ON TABLE managed_postgres_cap_events IS 'Compute cap thresholds a managed PostgreSQL usage subject reached in a UTC month; written only by apid (ADR-20261025094915).';

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname = 'platform_mail_producer_outbox_template_check_v2') THEN
    ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check_v2
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap')) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT platform_mail_producer_outbox_template_check_v2;

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname = 'platform_mail_producer_outbox_template_check') THEN
    ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap')) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT platform_mail_producer_outbox_template_check;

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_template_check_v2;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname = 'platform_mail_producer_outbox_verification_check_v2') THEN
    ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check_v2
    CHECK (
        (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
            AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
        OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap') AND deletion_requested_at IS NULL AND restore_until IS NULL
            AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
        OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
            AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
                AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
                AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
            OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
                AND verification_key_id='' AND verification_origin='')))
    ) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT platform_mail_producer_outbox_verification_check_v2;

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname = 'platform_mail_producer_outbox_verification_check') THEN
    ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_verification_check
    CHECK (
        (template='account_deletion_pending' AND deletion_requested_at IS NOT NULL AND restore_until IS NOT NULL
            AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
        OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap') AND deletion_requested_at IS NULL AND restore_until IS NULL
            AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0 AND verification_key_id='' AND verification_origin='')
        OR (template IN ('email_verification','password_reset','magic_link','mfa_disable_request') AND deletion_requested_at IS NULL AND restore_until IS NULL
            AND ((state IN ('queued','claimed') AND verification_token_hash IS NOT NULL AND octet_length(verification_token_hash)=32
                AND octet_length(sealed_verification) BETWEEN 64 AND 4096 AND verification_key_id ~ '^[0-9a-f]{64}$'
                AND length(verification_origin) BETWEEN 9 AND 2048 AND verification_origin ~ '^https://[^/?#[:space:]]+$')
            OR (state NOT IN ('queued','claimed') AND verification_token_hash IS NULL AND octet_length(sealed_verification)=0
                AND verification_key_id='' AND verification_origin='')))
    ) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT platform_mail_producer_outbox_verification_check;

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_verification_check_v2;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname = 'platform_mail_producer_outbox_security_alert_check_v2') THEN
    ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check_v2
    CHECK (
        (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
        OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap') AND
            ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
            OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
    ) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT platform_mail_producer_outbox_security_alert_check_v2;

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass AND conname = 'platform_mail_producer_outbox_security_alert_check') THEN
    ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_security_alert_check
    CHECK (
        (template NOT IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')
        OR (template IN ('mfa_recovery_used','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap') AND
            ((state IN ('queued','claimed') AND octet_length(sealed_security_alert) BETWEEN 64 AND 4096 AND security_alert_key_id ~ '^[0-9a-f]{64}$')
            OR (state NOT IN ('queued','claimed') AND octet_length(sealed_security_alert)=0 AND security_alert_key_id='')))
    ) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_producer_outbox VALIDATE CONSTRAINT platform_mail_producer_outbox_security_alert_check;

ALTER TABLE platform_mail_producer_outbox DROP CONSTRAINT IF EXISTS platform_mail_producer_outbox_security_alert_check_v2;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_outbox_reconciliations'::regclass AND conname = 'platform_mail_outbox_reconciliations_template_check_v2') THEN
    ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check_v2
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap')) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_outbox_reconciliations VALIDATE CONSTRAINT platform_mail_outbox_reconciliations_template_check_v2;

ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check;

-- +goose StatementBegin
DO $cap_mail$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_outbox_reconciliations'::regclass AND conname = 'platform_mail_outbox_reconciliations_template_check') THEN
    ALTER TABLE platform_mail_outbox_reconciliations ADD CONSTRAINT platform_mail_outbox_reconciliations_template_check
    CHECK (template IN ('account_deletion_pending','email_verification','password_reset','magic_link','mfa_recovery_used','mfa_disable_request','mfa_disabled','password_changed','mfa_enabled','payment_failed','account_restored','account_suspended','nonpayment_deletion','quota_warning','subscription_ended','deployment_failed','managed_postgres_cap')) NOT VALID;
  END IF;
END
$cap_mail$;
-- +goose StatementEnd

ALTER TABLE platform_mail_outbox_reconciliations VALIDATE CONSTRAINT platform_mail_outbox_reconciliations_template_check;

ALTER TABLE platform_mail_outbox_reconciliations DROP CONSTRAINT IF EXISTS platform_mail_outbox_reconciliations_template_check_v2;

RESET lock_timeout;


-- Replacing the template CHECKs locks the two mail outbox tables briefly; each
-- replacement is added NOT VALID and 20261029093627468 validates it, so the
-- full check runs without the exclusive lock.
SET LOCAL lock_timeout = '5s';
-- ADR-20261027090010 §8: an agent run may mail a short summary to its account's own
-- address. apid's producer outbox captures agentd's email delivery records
-- into the sealed agent_run_delivered template, the way it captures
-- deployment failures; it reads agent_deliveries and never writes them.
ALTER TABLE platform_mail_producer_outbox ADD COLUMN IF NOT EXISTS agent_delivery_id uuid;
DO $do$
DECLARE
    target record;
    definition text;
    widened text;
BEGIN
    FOR target IN SELECT * FROM (VALUES
        ('platform_mail_producer_outbox', 'platform_mail_producer_outbox_template_check', 1),
        ('platform_mail_producer_outbox', 'platform_mail_producer_outbox_verification_check', 1),
        ('platform_mail_producer_outbox', 'platform_mail_producer_outbox_security_alert_check', 2),
        ('platform_mail_outbox_reconciliations', 'platform_mail_outbox_reconciliations_template_check', 1)) AS t(rel, name, lists)
    LOOP
        SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
            WHERE conrelid = target.rel::regclass AND conname = target.name;
        CONTINUE WHEN position('agent_run_delivered' IN definition) > 0;
        -- The template ends each list that holds deployment_failed, after
        -- any template a later migration added behind it.
        IF (SELECT count(*) FROM regexp_matches(definition, '''deployment_failed''::text(, ''[a-z_]+''::text)*\]', 'g')) <> target.lists THEN
            RAISE EXCEPTION '% has an unexpected shape: %', target.name, definition;
        END IF;
        widened := regexp_replace(definition, '(''deployment_failed''::text(, ''[a-z_]+''::text)*)\]', '\1, ''agent_run_delivered''::text]', 'g');
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', target.rel, target.name);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I %s NOT VALID', target.rel, target.name, widened);
    END LOOP;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'platform_mail_producer_outbox'::regclass
        AND conname = 'platform_mail_producer_outbox_agent_delivery_check') THEN
        ALTER TABLE platform_mail_producer_outbox ADD CONSTRAINT platform_mail_producer_outbox_agent_delivery_check
            CHECK ((template = 'agent_run_delivered') = (agent_delivery_id IS NOT NULL)) NOT VALID;
    END IF;
END;
$do$;

-- The first enabled capture records where it starts, so enabling the
-- template never mails runs that finished before it.
CREATE TABLE IF NOT EXISTS platform_mail_agent_run_capture (
    namespace   text NOT NULL CHECK (namespace ~ '^[a-z][a-z0-9_-]{0,63}$'),
    producer_id text NOT NULL CHECK (producer_id ~ '^[a-z][a-z0-9_-]{0,31}$'),
    started_at  timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(started_at)),
    recovery_id uuid NOT NULL,
    PRIMARY KEY (namespace, producer_id)
);
-- One receipt per captured delivery: agentd reads it to end the delivery.
-- No address, summary or result text is copied here.
CREATE TABLE IF NOT EXISTS platform_mail_agent_run_observations (
    delivery_id uuid PRIMARY KEY REFERENCES agent_deliveries (id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    disposition text NOT NULL CHECK (disposition IN ('queued', 'unavailable', 'expired', 'stale')),
    intent_id   uuid UNIQUE REFERENCES platform_mail_producer_outbox (id) ON DELETE SET NULL,
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(observed_at)),
    CHECK (disposition = 'queued' OR intent_id IS NULL)
);
CREATE INDEX IF NOT EXISTS platform_mail_agent_run_observations_account_idx ON platform_mail_agent_run_observations (account_id);

SET lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_restore_slot_notices (
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('ending', 'expired')),
    slot_until timestamptz NOT NULL CHECK (isfinite(slot_until)),
    restorable_until timestamptz CHECK (restorable_until IS NULL OR isfinite(restorable_until)),
    recorded_at timestamptz NOT NULL CHECK (isfinite(recorded_at)),
    mail_intent_id uuid,
    PRIMARY KEY (database_id, kind),
    CHECK ((kind = 'expired') = (restorable_until IS NOT NULL))
);
COMMENT ON TABLE managed_postgres_restore_slot_notices IS 'Restore slot notices for a managed PostgreSQL copy (ending soon, delete scheduled); written only by apid (ADR-20261031123259).';

-- +goose StatementBegin
DO $slot_mail$
DECLARE
    target record;
    constraint_name name;
    definition text;
BEGIN
    FOR target IN SELECT * FROM (VALUES
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_template_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_verification(_v2)?_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_security_alert_check$', 2),
        ('platform_mail_outbox_reconciliations', '^platform_mail_outbox_reconciliations_template_check$', 1)) AS t(rel, pattern, lists)
    LOOP
        SELECT conname, pg_get_constraintdef(oid) INTO STRICT constraint_name, definition FROM pg_constraint
            WHERE conrelid = target.rel::regclass AND conname ~ target.pattern;
        CONTINUE WHEN position('managed_postgres_restore_slot' IN definition) > 0;
        -- The template ends each list that holds managed_postgres_cap, after
        -- any template a later migration added behind it.
        IF (SELECT count(*) FROM regexp_matches(definition, '''managed_postgres_cap''::text(, ''[a-z_]+''::text)*\]', 'g')) <> target.lists THEN
            RAISE EXCEPTION '% has an unexpected shape: %', constraint_name, definition;
        END IF;
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', target.rel, constraint_name);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I %s NOT VALID', target.rel, constraint_name,
            regexp_replace(definition, '(''managed_postgres_cap''::text(, ''[a-z_]+''::text)*)\]', '\1, ''managed_postgres_restore_slot''::text]', 'g'));
    END LOOP;
END
$slot_mail$;
-- +goose StatementEnd

-- +goose StatementBegin
-- VALIDATE takes only a SHARE UPDATE EXCLUSIVE lock, so writes continue.
DO $slot_validate$
DECLARE
    target record;
BEGIN
    FOR target IN SELECT t.relname, c.conname FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
        WHERE NOT c.convalidated AND t.relnamespace = current_schema()::regnamespace
          AND t.relname IN ('platform_mail_producer_outbox', 'platform_mail_outbox_reconciliations')
          AND position('managed_postgres_restore_slot' IN pg_get_constraintdef(c.oid)) > 0
    LOOP
        EXECUTE format('ALTER TABLE %I VALIDATE CONSTRAINT %I', target.relname, target.conname);
    END LOOP;
END
$slot_validate$;
-- +goose StatementEnd

RESET lock_timeout;


SET lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_plan_excess_notices (
    database_id uuid PRIMARY KEY REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    reason text NOT NULL CHECK (reason IN ('database_limit', 'service_class')),
    recorded_at timestamptz NOT NULL CHECK (isfinite(recorded_at)),
    mail_intent_id uuid
);
COMMENT ON TABLE managed_postgres_plan_excess_notices IS 'Notices for managed PostgreSQL databases suspended past their plan; written only by apid (ADR-20261102125208).';

-- +goose StatementBegin
DO $plan_excess_mail$
DECLARE
    target record;
    constraint_name name;
    definition text;
BEGIN
    FOR target IN SELECT * FROM (VALUES
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_template_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_verification(_v2)?_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_security_alert_check$', 2),
        ('platform_mail_outbox_reconciliations', '^platform_mail_outbox_reconciliations_template_check$', 1)) AS t(rel, pattern, lists)
    LOOP
        SELECT conname, pg_get_constraintdef(oid) INTO STRICT constraint_name, definition FROM pg_constraint
            WHERE conrelid = target.rel::regclass AND conname ~ target.pattern;
        CONTINUE WHEN position('managed_postgres_plan_excess' IN definition) > 0;
        -- The template ends each list that holds managed_postgres_cap, after
        -- any template a later migration added behind it.
        IF (SELECT count(*) FROM regexp_matches(definition, '''managed_postgres_cap''::text(, ''[a-z_]+''::text)*\]', 'g')) <> target.lists THEN
            RAISE EXCEPTION '% has an unexpected shape: %', constraint_name, definition;
        END IF;
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', target.rel, constraint_name);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I %s NOT VALID', target.rel, constraint_name,
            regexp_replace(definition, '(''managed_postgres_cap''::text(, ''[a-z_]+''::text)*)\]', '\1, ''managed_postgres_plan_excess''::text]', 'g'));
    END LOOP;
END
$plan_excess_mail$;
-- +goose StatementEnd

-- +goose StatementBegin
-- VALIDATE takes only a SHARE UPDATE EXCLUSIVE lock, so writes continue.
DO $plan_excess_validate$
DECLARE
    target record;
BEGIN
    FOR target IN SELECT t.relname, c.conname FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
        WHERE NOT c.convalidated AND t.relnamespace = current_schema()::regnamespace
          AND t.relname IN ('platform_mail_producer_outbox', 'platform_mail_outbox_reconciliations')
          AND position('managed_postgres_plan_excess' IN pg_get_constraintdef(c.oid)) > 0
    LOOP
        EXECUTE format('ALTER TABLE %I VALIDATE CONSTRAINT %I', target.relname, target.conname);
    END LOOP;
END
$plan_excess_validate$;
-- +goose StatementEnd

RESET lock_timeout;


-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE managed_postgres_plan_excess_notices
    ADD COLUMN IF NOT EXISTS delete_at timestamptz;
-- +goose StatementEnd
-- +goose StatementBegin
DO $check$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'managed_postgres_plan_excess_notices'::regclass
      AND conname = 'managed_postgres_plan_excess_notices_delete_at_check'
  ) THEN
    ALTER TABLE managed_postgres_plan_excess_notices
      ADD CONSTRAINT managed_postgres_plan_excess_notices_delete_at_check
      CHECK (delete_at IS NULL OR (isfinite(delete_at) AND mail_intent_id IS NOT NULL)) NOT VALID;
  END IF;
END
$check$;
-- +goose StatementEnd


-- +goose StatementBegin
SET lock_timeout = '5s';
DO $widen$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'managed_postgres_cap_events'::regclass
      AND conname = 'managed_postgres_cap_events_threshold_v2_check'
  ) THEN
    ALTER TABLE managed_postgres_cap_events
      ADD CONSTRAINT managed_postgres_cap_events_threshold_v2_check
      CHECK (threshold IN ('warning', 'allowance', 'ceiling_warning', 'suspended', 'egress_held')) NOT VALID;
  END IF;
END
$widen$;
-- +goose StatementEnd
-- +goose StatementBegin
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_cap_events VALIDATE CONSTRAINT managed_postgres_cap_events_threshold_v2_check;
-- +goose StatementEnd
-- +goose StatementBegin
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_cap_events DROP CONSTRAINT IF EXISTS managed_postgres_cap_events_threshold_check;
-- +goose StatementEnd


-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE managed_postgres_plan_excess_notices
    ADD COLUMN IF NOT EXISTS reminder_mail_intent_id uuid;
-- +goose StatementEnd


SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_egress_hold_notices (
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL
        CHECK (period_start = (date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')),
    subject_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    reached_at timestamptz NOT NULL CHECK (isfinite(reached_at) AND reached_at >= period_start),
    used_bytes bigint NOT NULL CHECK (used_bytes >= 0),
    allowance_bytes bigint NOT NULL CHECK (allowance_bytes > 0),
    ceiling_bytes bigint NOT NULL CHECK (ceiling_bytes >= allowance_bytes),
    overage_billed boolean NOT NULL,
    mail_intent_id uuid,
    PRIMARY KEY (database_id, period_start)
);
CREATE INDEX IF NOT EXISTS managed_postgres_egress_hold_notices_subject_idx
    ON managed_postgres_egress_hold_notices (subject_id);
COMMENT ON TABLE managed_postgres_egress_hold_notices IS 'Managed PostgreSQL databases held for sending their own monthly egress allowance, one row per database and UTC month; written only by apid (ADR-20261110160000).';


SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_compute_starts (
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    provider_operation_id text NOT NULL CHECK (provider_operation_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    started_at timestamptz NOT NULL CHECK (isfinite(started_at)),
    suspended_at timestamptz CHECK (suspended_at IS NULL OR (isfinite(suspended_at) AND suspended_at >= started_at)),
    cause text NOT NULL CHECK (cause IN ('app_wake', 'cron', 'request', 'app_start', 'running_app', 'external')),
    cause_app_id uuid,
    cause_detail text NOT NULL DEFAULT '' CHECK (length(cause_detail) <= 512),
    recorded_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(recorded_at)),
    PRIMARY KEY (database_id, provider_operation_id),
    CHECK ((cause IN ('app_wake', 'external')) OR cause_app_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS managed_postgres_compute_starts_started_idx
    ON managed_postgres_compute_starts (database_id, started_at DESC);
CREATE INDEX IF NOT EXISTS managed_postgres_compute_starts_account_idx
    ON managed_postgres_compute_starts (account_id, started_at DESC);
CREATE INDEX IF NOT EXISTS managed_postgres_compute_starts_prune_idx
    ON managed_postgres_compute_starts (started_at);
COMMENT ON TABLE managed_postgres_compute_starts IS 'Starts of a managed PostgreSQL database''s compute with their likely cause (diagnosis, never billing); pruned after 30 days; written only by apid.';

-- One row per wake-with-app claim, so a start read an hour later still finds
-- the claim that caused it after later claims moved last_started_at.
CREATE TABLE IF NOT EXISTS managed_postgres_app_wake_starts (
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    claimed_at timestamptz NOT NULL CHECK (isfinite(claimed_at)),
    PRIMARY KEY (database_id, claimed_at)
);
CREATE INDEX IF NOT EXISTS managed_postgres_app_wake_starts_prune_idx
    ON managed_postgres_app_wake_starts (claimed_at);
COMMENT ON TABLE managed_postgres_app_wake_starts IS 'Wake-with-app start claims, matched to recorded compute starts; pruned with them after 30 days; written only by apid.';

CREATE TABLE IF NOT EXISTS managed_postgres_awake_notices (
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    week_start date NOT NULL,
    awake_seconds bigint NOT NULL CHECK (awake_seconds >= 0),
    starts integer NOT NULL CHECK (starts >= 0),
    cause text NOT NULL CHECK (cause IN ('app_wake', 'cron', 'request', 'app_start', 'running_app', 'external')),
    cause_app_id uuid,
    cause_detail text NOT NULL DEFAULT '' CHECK (length(cause_detail) <= 512),
    cause_starts integer NOT NULL CHECK (cause_starts >= 0 AND cause_starts <= starts),
    recorded_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(recorded_at)),
    mailed_at timestamptz CHECK (mailed_at IS NULL OR isfinite(mailed_at)),
    PRIMARY KEY (database_id, week_start)
);
COMMENT ON TABLE managed_postgres_awake_notices IS 'Weekly notices that one cause kept a managed PostgreSQL database awake; mailed once; written only by apid.';


SET lock_timeout = '5s';

-- +goose StatementBegin
DO $awake_mail$
DECLARE
    target record;
    constraint_name name;
    definition text;
BEGIN
    FOR target IN SELECT * FROM (VALUES
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_template_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_verification(_v2)?_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_security_alert_check$', 2),
        ('platform_mail_outbox_reconciliations', '^platform_mail_outbox_reconciliations_template_check$', 1)) AS t(rel, pattern, lists)
    LOOP
        SELECT conname, pg_get_constraintdef(oid) INTO STRICT constraint_name, definition FROM pg_constraint
            WHERE conrelid = target.rel::regclass AND conname ~ target.pattern;
        CONTINUE WHEN position('managed_postgres_awake' IN definition) > 0;
        -- The template ends each list that holds managed_postgres_cap, after
        -- any template a later migration added behind it.
        IF (SELECT count(*) FROM regexp_matches(definition, '''managed_postgres_cap''::text(, ''[a-z_]+''::text)*\]', 'g')) <> target.lists THEN
            RAISE EXCEPTION '% has an unexpected shape: %', constraint_name, definition;
        END IF;
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', target.rel, constraint_name);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I %s NOT VALID', target.rel, constraint_name,
            regexp_replace(definition, '(''managed_postgres_cap''::text(, ''[a-z_]+''::text)*)\]', '\1, ''managed_postgres_awake''::text]', 'g'));
    END LOOP;
END
$awake_mail$;
-- +goose StatementEnd

-- +goose StatementBegin
-- VALIDATE takes only a SHARE UPDATE EXCLUSIVE lock, so writes continue.
DO $awake_validate$
DECLARE
    target record;
BEGIN
    FOR target IN SELECT t.relname, c.conname FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
        WHERE NOT c.convalidated AND t.relnamespace = current_schema()::regnamespace
          AND t.relname IN ('platform_mail_producer_outbox', 'platform_mail_outbox_reconciliations')
          AND position('managed_postgres_awake' IN pg_get_constraintdef(c.oid)) > 0
    LOOP
        EXECUTE format('ALTER TABLE %I VALIDATE CONSTRAINT %I', target.relname, target.conname);
    END LOOP;
END
$awake_validate$;
-- +goose StatementEnd

RESET lock_timeout;


SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §5: one row per weekly secret rotation digest mailed,
-- by the account that owns the secrets, the account it went to and the
-- Monday of its ISO week. apid inserts it in the transaction that queues the
-- email, so a recipient gets at most one digest per owner and week.
CREATE TABLE IF NOT EXISTS secret_rotation_digest_notices (
    owner_account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    recipient_account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    week_start date NOT NULL CHECK (extract(isodow FROM week_start) = 1),
    mailed_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(mailed_at)),
    PRIMARY KEY (owner_account_id, recipient_account_id, week_start)
);
CREATE INDEX IF NOT EXISTS secret_rotation_digest_notices_recipient_idx
    ON secret_rotation_digest_notices (recipient_account_id);
COMMENT ON TABLE secret_rotation_digest_notices IS 'Weekly secret rotation digests mailed, one per owner, recipient and ISO week; written only by apid.';


SET lock_timeout = '5s';

-- +goose StatementBegin
DO $due_mail$
DECLARE
    target record;
    constraint_name name;
    definition text;
BEGIN
    FOR target IN SELECT * FROM (VALUES
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_template_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_verification(_v2)?_check$', 1),
        ('platform_mail_producer_outbox', '^platform_mail_producer_outbox_security_alert_check$', 2),
        ('platform_mail_outbox_reconciliations', '^platform_mail_outbox_reconciliations_template_check$', 1)) AS t(rel, pattern, lists)
    LOOP
        SELECT conname, pg_get_constraintdef(oid) INTO STRICT constraint_name, definition FROM pg_constraint
            WHERE conrelid = target.rel::regclass AND conname ~ target.pattern;
        CONTINUE WHEN position('secret_rotation_due' IN definition) > 0;
        -- The template ends each list that holds managed_postgres_cap, after
        -- managed_postgres_awake and any template added behind it.
        IF (SELECT count(*) FROM regexp_matches(definition, '''managed_postgres_cap''::text(, ''[a-z_]+''::text)*\]', 'g')) <> target.lists THEN
            RAISE EXCEPTION '% has an unexpected shape: %', constraint_name, definition;
        END IF;
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', target.rel, constraint_name);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I %s NOT VALID', target.rel, constraint_name,
            regexp_replace(definition, '(''managed_postgres_cap''::text(, ''[a-z_]+''::text)*)\]', '\1, ''secret_rotation_due''::text]', 'g'));
    END LOOP;
END
$due_mail$;
-- +goose StatementEnd

-- +goose StatementBegin
-- VALIDATE takes only a SHARE UPDATE EXCLUSIVE lock, so writes continue.
DO $due_validate$
DECLARE
    target record;
BEGIN
    FOR target IN SELECT t.relname, c.conname FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
        WHERE NOT c.convalidated AND t.relnamespace = current_schema()::regnamespace
          AND t.relname IN ('platform_mail_producer_outbox', 'platform_mail_outbox_reconciliations')
          AND position('secret_rotation_due' IN pg_get_constraintdef(c.oid)) > 0
    LOOP
        EXECUTE format('ALTER TABLE %I VALIDATE CONSTRAINT %I', target.relname, target.conname);
    END LOOP;
END
$due_validate$;
-- +goose StatementEnd

RESET lock_timeout;


SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS managed_postgres_history_limit_notices (
    subject_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    period_start timestamptz NOT NULL
        CHECK (period_start = (date_trunc('month', period_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')),
    reached_at timestamptz NOT NULL CHECK (isfinite(reached_at) AND reached_at >= period_start),
    used_byte_seconds bigint NOT NULL CHECK (used_byte_seconds >= 0),
    included_byte_seconds bigint NOT NULL CHECK (included_byte_seconds > 0),
    limit_byte_seconds bigint NOT NULL CHECK (limit_byte_seconds >= included_byte_seconds),
    mail_intent_id uuid,
    PRIMARY KEY (subject_id, period_start)
);
COMMENT ON TABLE managed_postgres_history_limit_notices IS 'Managed PostgreSQL subjects whose restore window the history limit shortened, one row per subject and UTC month; written only by apid (ADR-20261123062111 D2).';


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


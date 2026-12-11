-- Customer update emails (ADR-20261209093623 slice 4b). The admin API's
-- POST /admin/v1/orgs/{id}/notify sends the customer_update type, so an app
-- may save its own template for it.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gregale_auth.email_templates DROP CONSTRAINT email_templates_type_check,
    ADD CONSTRAINT email_templates_type_check CHECK (type IN ('signup', 'invite', 'magiclink', 'recovery', 'email_change', 'code', 'security_notice', 'organization_invitation', 'signup_approved', 'new_device', 'customer_update'));

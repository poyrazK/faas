-- name: ReadAppWakeLifecycle :one
-- The scheduler needs a fresh snapshot after boot. Keep missing owners
-- distinguishable from missing apps, and leave ownership policy to Go.
SELECT a.status AS app_status, a.account_id, a.org_id,
       o.personal_org, o.personal_owner_account_id, o.resource_ownership_enabled,
       o.status AS org_status, o.deleted_pending, o.abuse_hold_at AS org_hold_at,
       ac.status AS account_status, ac.abuse_hold_at AS account_hold_at
FROM apps a
LEFT JOIN orgs o ON o.id = a.org_id
LEFT JOIN accounts ac ON ac.id = a.account_id
    AND (a.org_id IS NULL OR o.personal_org OR NOT o.resource_ownership_enabled)
WHERE a.id = $1;

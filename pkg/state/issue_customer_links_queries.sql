-- ADR-20261209093623 slice 4: customers (platform tenants) linked to a
-- canonical issue. apid is the only writer; callers lock the app first
-- (IssueLockApp), which serializes the cap check against concurrent links.

-- name: IssueCustomerLinkList :many
SELECT l.platform_tenant_id, t.external_ref, t.name, t.status, l.source, l.linked_by_account_id, l.created_at
FROM issue_customer_links l
JOIN platform_tenants t ON t.id = l.platform_tenant_id AND t.account_id = l.account_id
WHERE l.issue_id = sqlc.arg(issue_id) AND l.account_id = sqlc.arg(account_id)
ORDER BY l.created_at, l.platform_tenant_id;

-- name: IssueCustomerLinkCount :one
SELECT count(*)::bigint FROM issue_customer_links WHERE issue_id = sqlc.arg(issue_id);

-- name: IssueCustomerLinkKnownTenants :many
-- The named tenants that belong to the account, and whether each is
-- linked already. Unknown IDs are absent, so the caller can tell them apart.
SELECT t.id, (l.issue_id IS NOT NULL)::boolean AS linked
FROM platform_tenants t
LEFT JOIN issue_customer_links l ON l.issue_id = sqlc.arg(issue_id) AND l.platform_tenant_id = t.id
WHERE t.account_id = sqlc.arg(account_id) AND t.id = ANY(sqlc.arg(tenant_ids)::uuid[]);

-- name: IssueCustomerAffectedTenants :many
-- Verified customers the issue (and the issues merged into it) hurt that
-- are not linked yet, most events first.
SELECT e.verified_platform_tenant_id::uuid AS platform_tenant_id, count(*)::bigint AS events
FROM issue_events e
JOIN platform_tenants t ON t.id = e.verified_platform_tenant_id AND t.account_id = sqlc.arg(account_id)
WHERE e.issue_id IN (SELECT sqlc.arg(issue_id)::uuid UNION ALL SELECT issue_id FROM issue_group_links WHERE canonical_issue_id = sqlc.arg(issue_id))
  AND e.verified_platform_tenant_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM issue_customer_links l WHERE l.issue_id = sqlc.arg(issue_id) AND l.platform_tenant_id = e.verified_platform_tenant_id)
GROUP BY e.verified_platform_tenant_id
ORDER BY events DESC, e.verified_platform_tenant_id;

-- name: IssueCustomerLinkInsert :execrows
-- Links made together keep the order given (most events first for
-- --affected): each row is a microsecond after the one before it, so lists
-- and the issue.resolved event, which order by created_at, follow it.
-- clock_timestamp, not now(), so manual links made first in the same
-- transaction stay ahead of the affected ones.
INSERT INTO issue_customer_links (issue_id, platform_tenant_id, account_id, app_id, source, linked_by_account_id, created_at)
SELECT sqlc.arg(issue_id), t.id, t.account_id, sqlc.arg(app_id), sqlc.arg(source), sqlc.narg(actor),
       clock_timestamp() + make_interval(secs => g.ord / 1000000.0)
FROM unnest(sqlc.arg(tenant_ids)::uuid[]) WITH ORDINALITY AS g(id, ord)
JOIN platform_tenants t ON t.id = g.id
WHERE t.account_id = sqlc.arg(account_id)
ORDER BY g.ord
ON CONFLICT (issue_id, platform_tenant_id) DO NOTHING;

-- name: IssueCustomerLinkDelete :execrows
DELETE FROM issue_customer_links
WHERE issue_id = sqlc.arg(issue_id) AND account_id = sqlc.arg(account_id) AND platform_tenant_id = sqlc.arg(tenant_id);

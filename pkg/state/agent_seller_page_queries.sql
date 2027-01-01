-- name: GetAgentSellerPage :one
-- domain_live: the domain is still a verified custom domain of the account's
-- own app, so the page is served on it (ADR-20261222164500 amendment 8).
SELECT p.seller_name, p.home_url, p.accent_color, COALESCE(p.domain::text, '')::text AS domain, (p.logo IS NOT NULL)::boolean AS has_logo, p.updated_at,
       EXISTS (SELECT 1 FROM custom_domains d JOIN apps a ON a.id = d.app_id
               WHERE d.domain = p.domain AND d.verified_at IS NOT NULL AND d.environment_id IS NULL
                 AND a.account_id = p.account_id AND a.status <> 'deleted')::boolean AS domain_live
FROM agent_seller_pages p WHERE p.account_id = sqlc.arg(account_id);

-- name: PutAgentSellerPage :exec
INSERT INTO agent_seller_pages (account_id, seller_name, home_url, accent_color, domain)
VALUES (sqlc.arg(account_id), sqlc.arg(seller_name), sqlc.arg(home_url), sqlc.arg(accent_color), sqlc.narg(domain)::text::citext)
ON CONFLICT (account_id) DO UPDATE SET seller_name = EXCLUDED.seller_name, home_url = EXCLUDED.home_url,
    accent_color = EXCLUDED.accent_color, domain = EXCLUDED.domain, updated_at = now();

-- name: AgentPageDomainOwned :one
-- FOR SHARE: the domain cannot leave the account before the page takes it.
SELECT d.domain::text AS domain FROM custom_domains d JOIN apps a ON a.id = d.app_id
WHERE d.domain = sqlc.arg(domain)::text::citext AND d.verified_at IS NOT NULL AND d.environment_id IS NULL
  AND a.account_id = sqlc.arg(account_id) AND a.status <> 'deleted'
FOR SHARE OF d;

-- name: ReleaseAgentPageDomain :exec
-- A page that kept a domain its account no longer owns gives it up.
UPDATE agent_seller_pages SET domain = NULL, updated_at = now()
WHERE domain = sqlc.arg(domain)::text::citext AND account_id <> sqlc.arg(account_id);

-- name: PutAgentSellerPageLogo :exec
INSERT INTO agent_seller_pages (account_id, logo, logo_type) VALUES (sqlc.arg(account_id), sqlc.narg(logo), sqlc.narg(logo_type))
ON CONFLICT (account_id) DO UPDATE SET logo = EXCLUDED.logo, logo_type = EXCLUDED.logo_type, updated_at = now();

-- name: GetAgentSellerPageLogo :one
SELECT logo, logo_type::text AS logo_type FROM agent_seller_pages WHERE account_id = sqlc.arg(account_id) AND logo IS NOT NULL;

-- name: ListAgentPageDomains :many
-- The hosts the edge gives to the agents page. An app's other domains, and a
-- domain its owner lost, are not in it.
SELECT p.domain::text AS domain, p.account_id FROM agent_seller_pages p
JOIN custom_domains d ON d.domain = p.domain JOIN apps a ON a.id = d.app_id
WHERE d.verified_at IS NOT NULL AND d.environment_id IS NULL AND a.account_id = p.account_id AND a.status <> 'deleted'
  AND (sqlc.narg(host)::text IS NULL OR p.domain = sqlc.narg(host)::text::citext)
ORDER BY p.domain LIMIT 10000;

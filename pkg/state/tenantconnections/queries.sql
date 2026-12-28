-- name: LockAccount :one
SELECT id FROM accounts WHERE id=sqlc.arg(account_id)::text::uuid FOR UPDATE;

-- name: TenantStatus :one
SELECT status FROM platform_tenants WHERE id=sqlc.arg(tenant_id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: CountClients :one
SELECT count(*)::integer FROM tenant_oauth_clients WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertClient :one
INSERT INTO tenant_oauth_clients (account_id,platform_tenant_id,provider,display_name,client_id,client_secret_sealed,return_origins)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.narg(tenant_id)::text::uuid,sqlc.arg(provider),sqlc.arg(display_name),sqlc.arg(client_id),sqlc.arg(client_secret_sealed),sqlc.arg(return_origins))
RETURNING id::text AS id, created_at, updated_at;

-- name: ListClients :many
SELECT id::text AS id, COALESCE(platform_tenant_id::text,'')::text AS tenant_id, provider, display_name, client_id,
 (client_secret_sealed IS NOT NULL)::boolean AS has_secret, return_origins, created_at, updated_at
 FROM tenant_oauth_clients WHERE account_id=sqlc.arg(account_id)::text::uuid ORDER BY provider, created_at, id;

-- name: ClientForTenant :one
-- A tenant's own client wins over the account's.
SELECT id::text AS id, client_id, return_origins FROM tenant_oauth_clients
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND provider=sqlc.arg(provider)
 AND (platform_tenant_id IS NULL OR platform_tenant_id=sqlc.arg(tenant_id)::text::uuid)
 ORDER BY platform_tenant_id NULLS LAST LIMIT 1;

-- name: DeleteClientIfIdle :execrows
DELETE FROM tenant_oauth_clients o WHERE o.id=sqlc.arg(id)::text::uuid AND o.account_id=sqlc.arg(account_id)::text::uuid
 AND NOT EXISTS (SELECT 1 FROM tenant_connections c WHERE c.oauth_client_id=o.id AND c.state IN ('active','refreshing'));

-- name: ClientExists :one
SELECT EXISTS (SELECT 1 FROM tenant_oauth_clients WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid)::boolean;

-- name: CountConnections :one
-- Revoked rows are history, and a pending row whose link has lapsed holds nothing.
SELECT count(*)::integer FROM tenant_connections c LEFT JOIN tenant_connection_attempts a ON a.connection_id=c.id
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.state<>'revoked'
 AND NOT (c.state='pending' AND a.expires_at<now());

-- name: InsertConnection :one
INSERT INTO tenant_connections (account_id,platform_tenant_id,oauth_client_id,provider,scopes)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(tenant_id)::text::uuid,sqlc.arg(client_id)::text::uuid,sqlc.arg(provider),sqlc.arg(scopes))
RETURNING id::text AS id;

-- name: InsertAttempt :exec
INSERT INTO tenant_connection_attempts (connection_id,account_id,link_sha256,return_url,expires_at)
VALUES (sqlc.arg(connection_id)::text::uuid,sqlc.arg(account_id)::text::uuid,sqlc.arg(link_sha256),sqlc.arg(return_url),
 now()+make_interval(secs => sqlc.arg(ttl_sec)::integer));

-- name: ListConnections :many
SELECT id::text AS id, platform_tenant_id::text AS tenant_id, provider, scopes, state, reason, expires_at, created_at, updated_at, connected_at
 FROM tenant_connections WHERE account_id=sqlc.arg(account_id)::text::uuid
 AND (sqlc.narg(tenant_id)::text IS NULL OR platform_tenant_id=sqlc.narg(tenant_id)::text::uuid)
 AND (sqlc.arg(after)::text='' OR id>NULLIF(sqlc.arg(after)::text,'')::uuid)
 ORDER BY id LIMIT sqlc.arg(page_size)::integer;

-- name: GetConnection :one
SELECT id::text AS id, platform_tenant_id::text AS tenant_id, provider, scopes, state, reason, expires_at, created_at, updated_at, connected_at
 FROM tenant_connections WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid;

-- name: OpenAttempt :one
-- The sign-in behind a link that has not been used, for the page.
SELECT c.id::text AS connection_id, c.provider, c.scopes, o.display_name, o.client_id, a.return_url, t.name AS tenant_name
 FROM tenant_connection_attempts a JOIN tenant_connections c ON c.id=a.connection_id
 JOIN tenant_oauth_clients o ON o.id=c.oauth_client_id
 JOIN platform_tenants t ON t.id=c.platform_tenant_id AND t.status='active'
 JOIN accounts acc ON acc.id=c.account_id AND acc.status NOT IN ('suspended','deleted_pending')
 WHERE a.link_sha256=sqlc.arg(link_sha256) AND a.phase='open' AND a.expires_at>now() AND c.state='pending';

-- name: BeginAuthorize :execrows
-- Uses the link up: a second browser finds nothing.
UPDATE tenant_connection_attempts SET phase='authorizing', state_sha256=sqlc.arg(state_sha256), browser_sha256=sqlc.arg(browser_sha256)
 WHERE link_sha256=sqlc.arg(link_sha256) AND phase='open' AND expires_at>now();

-- name: ReceiveCode :one
UPDATE tenant_connection_attempts a SET phase='exchanging', exchange_sealed=sqlc.arg(exchange_sealed)
 FROM tenant_connections c
 WHERE c.id=a.connection_id AND a.state_sha256=sqlc.arg(state_sha256) AND a.browser_sha256=sqlc.arg(browser_sha256)
 AND a.phase='authorizing' AND a.expires_at>now() AND c.state='pending'
RETURNING a.connection_id::text AS connection_id, a.account_id::text AS account_id, a.return_url;

-- name: RefuseAttempt :one
-- The customer declined, or the provider answered with an error.
UPDATE tenant_connection_attempts SET phase='done'
 WHERE state_sha256=sqlc.arg(state_sha256) AND browser_sha256=sqlc.arg(browser_sha256) AND phase='authorizing'
RETURNING connection_id::text AS connection_id, account_id::text AS account_id, return_url;

-- name: FailPending :exec
UPDATE tenant_connections SET state='reconnect_required', reason=sqlc.arg(reason), updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: ClaimExchange :one
-- A lease is taken once. An exchange whose outcome is unknown is never
-- repeated: the code may be spent.
UPDATE tenant_connection_attempts a SET lease_id=sqlc.arg(lease_id)::text::uuid, lease_until=now()+make_interval(secs => sqlc.arg(lease_sec)::integer)
 FROM tenant_connections c JOIN tenant_oauth_clients o ON o.id=c.oauth_client_id
 WHERE c.id=a.connection_id AND a.phase='exchanging' AND a.lease_id IS NULL AND a.expires_at>now() AND c.state='pending'
 AND a.connection_id=(SELECT n.connection_id FROM tenant_connection_attempts n
  WHERE n.phase='exchanging' AND n.lease_id IS NULL AND n.expires_at>now() ORDER BY n.expires_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING a.connection_id::text AS connection_id, c.account_id::text AS account_id, c.provider, c.scopes, o.client_id, o.client_secret_sealed, a.exchange_sealed;

-- name: ReplaceLive :exec
-- Reconnecting replaces the tenant's earlier grant.
UPDATE tenant_connections old SET state='revoked', reason='replaced', tokens_sealed=NULL, lease_id=NULL, lease_until=NULL, updated_at=now()
 FROM tenant_connections new WHERE new.id=sqlc.arg(id)::text::uuid AND old.platform_tenant_id=new.platform_tenant_id
 AND old.provider=new.provider AND old.id<>new.id AND old.state IN ('active','refreshing');

-- name: FinishAttempt :execrows
UPDATE tenant_connection_attempts SET phase='done', exchange_sealed=NULL
 WHERE connection_id=sqlc.arg(id)::text::uuid AND phase='exchanging' AND lease_id=sqlc.arg(lease_id)::text::uuid;

-- name: Activate :execrows
UPDATE tenant_connections SET state='active', reason='', tokens_sealed=sqlc.arg(tokens_sealed), expires_at=sqlc.narg(expires_at),
 refreshable=sqlc.arg(refreshable), refresh_after=now(), generation=generation+1, connected_at=now(), updated_at=now() WHERE id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: ExpireAttempts :many
-- Links nobody finished, and exchanges whose lease lapsed without an answer.
UPDATE tenant_connection_attempts SET phase='done', exchange_sealed=NULL
 WHERE phase<>'done' AND (lease_id IS NULL AND expires_at<now() OR lease_until<now())
RETURNING connection_id::text AS connection_id, (lease_id IS NOT NULL)::boolean AS uncertain;

-- name: Revoke :execrows
UPDATE tenant_connections SET state='revoked', reason=sqlc.arg(reason), tokens_sealed=NULL, lease_id=NULL, lease_until=NULL, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND account_id=sqlc.arg(account_id)::text::uuid AND state<>'revoked';

-- name: EndAttempt :exec
UPDATE tenant_connection_attempts SET phase='done', exchange_sealed=NULL WHERE connection_id=sqlc.arg(id)::text::uuid AND phase<>'done';

-- name: LiveConnection :one
-- What a run may use: its own tenant's grant, while tenant and account are active.
SELECT c.id::text AS id, c.state, c.scopes, c.tokens_sealed, c.generation, c.expires_at FROM tenant_connections c
 JOIN platform_tenants t ON t.id=c.platform_tenant_id AND t.account_id=c.account_id AND t.status='active'
 JOIN accounts acc ON acc.id=c.account_id AND acc.status NOT IN ('suspended','deleted_pending')
 WHERE c.account_id=sqlc.arg(account_id)::text::uuid AND c.platform_tenant_id=sqlc.arg(tenant_id)::text::uuid
 AND c.provider=sqlc.arg(provider) AND c.state IN ('active','refreshing');

-- name: LockConnectionTenant :exec
-- Two sign-ins of one tenant may finish together; only one may be live.
SELECT t.id FROM platform_tenants t JOIN tenant_connections c ON c.platform_tenant_id=t.id
 WHERE c.id=sqlc.arg(id)::text::uuid FOR UPDATE OF t;

-- name: ClaimRefresh :one
-- The next grant about to expire, of an active tenant and account.
UPDATE tenant_connections c SET state='refreshing', lease_id=sqlc.arg(lease_id)::text::uuid, lease_until=now()+make_interval(secs => sqlc.arg(lease_sec)::integer), updated_at=now()
 FROM tenant_oauth_clients o WHERE o.id=c.oauth_client_id AND c.id=(SELECT n.id FROM tenant_connections n
  JOIN platform_tenants t ON t.id=n.platform_tenant_id AND t.status='active'
  JOIN accounts acc ON acc.id=n.account_id AND acc.status NOT IN ('suspended','deleted_pending')
  WHERE n.state='active' AND n.refreshable AND n.refresh_after<=now() AND n.expires_at<now()+make_interval(secs => sqlc.arg(within_sec)::integer)
  ORDER BY n.expires_at LIMIT 1 FOR UPDATE OF n SKIP LOCKED)
RETURNING c.id::text AS id, c.account_id::text AS account_id, c.provider, c.scopes, o.client_id, o.client_secret_sealed, c.tokens_sealed;

-- name: ClaimRefreshOf :one
-- One grant whose access token the provider refused before its time. A
-- grant renewed a moment ago is left alone: the refusal is about something
-- else, and every refused call would spend another refresh token.
UPDATE tenant_connections c SET state='refreshing', lease_id=sqlc.arg(lease_id)::text::uuid, lease_until=now()+make_interval(secs => sqlc.arg(lease_sec)::integer), updated_at=now()
 FROM tenant_oauth_clients o, platform_tenants t, accounts acc
 WHERE o.id=c.oauth_client_id AND t.id=c.platform_tenant_id AND t.status='active' AND acc.id=c.account_id AND acc.status NOT IN ('suspended','deleted_pending')
 AND c.id=sqlc.arg(id)::text::uuid AND c.generation=sqlc.arg(generation)::bigint AND c.state='active' AND c.refreshable
 AND c.refresh_after<=now() AND c.updated_at<now()-make_interval(secs => sqlc.arg(quiet_sec)::integer)
RETURNING c.id::text AS id, c.account_id::text AS account_id, c.provider, c.scopes, o.client_id, o.client_secret_sealed, c.tokens_sealed;

-- name: FinishRefresh :execrows
UPDATE tenant_connections SET state='active', tokens_sealed=sqlc.arg(tokens_sealed), expires_at=sqlc.narg(expires_at), refresh_after=now(),
 generation=generation+1, lease_id=NULL, lease_until=NULL, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='refreshing' AND lease_id=sqlc.arg(lease_id)::text::uuid;

-- name: PostponeRefresh :execrows
-- The provider did not take the refresh: the grant is as it was.
UPDATE tenant_connections SET state='active', refresh_after=now()+make_interval(secs => sqlc.arg(wait_sec)::integer), lease_id=NULL, lease_until=NULL, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='refreshing' AND lease_id=sqlc.arg(lease_id)::text::uuid;

-- name: EndRefresh :execrows
UPDATE tenant_connections SET state='reconnect_required', reason=sqlc.arg(reason), tokens_sealed=NULL, lease_id=NULL, lease_until=NULL, updated_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND state='refreshing' AND lease_id=sqlc.arg(lease_id)::text::uuid;

-- name: ExpireGrants :many
-- Grants that lapsed without a way to renew them, and refreshes whose
-- answer was lost: the old refresh token may be spent.
UPDATE tenant_connections SET state='reconnect_required', reason=CASE WHEN state='refreshing' THEN 'refresh_uncertain' ELSE 'expired' END,
 tokens_sealed=NULL, lease_id=NULL, lease_until=NULL, updated_at=now()
 WHERE (state='active' AND NOT refreshable AND expires_at<now()) OR (state='refreshing' AND lease_until<now())
RETURNING id::text AS id, reason;

-- name: ClaimRevocation :one
-- Revoking twice is harmless, so the next attempt is the lease.
UPDATE tenant_connection_revocations r SET attempts=r.attempts+1, next_at=now()+make_interval(secs => LEAST(3600, 60*power(2,LEAST(r.attempts,6))::integer))
 WHERE r.id=(SELECT n.id FROM tenant_connection_revocations n WHERE n.next_at<=now() ORDER BY n.next_at LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING r.id::text AS id, r.connection_id::text AS connection_id, r.account_id::text AS account_id, r.provider, r.tokens_sealed;

-- name: SharesGrant :one
-- Whether the connection's tenant is connected through the same client at a
-- provider that would end both.
SELECT EXISTS (SELECT 1 FROM tenant_connections ended JOIN tenant_connections c ON c.platform_tenant_id=ended.platform_tenant_id AND c.id<>ended.id
 JOIN tenant_oauth_clients o ON o.id=c.oauth_client_id
 WHERE ended.id=sqlc.arg(connection_id)::text::uuid AND o.client_id=sqlc.arg(client_id) AND c.provider=ANY(sqlc.arg(providers)::text[])
 AND c.state IN ('active','refreshing'))::boolean;

-- name: DeleteRevocation :exec
DELETE FROM tenant_connection_revocations WHERE id=sqlc.arg(id)::text::uuid;

-- name: ExpireRevocations :execrows
DELETE FROM tenant_connection_revocations WHERE created_at<now()-make_interval(secs => sqlc.arg(keep_sec)::integer);

-- name: LatestByProvider :many
-- A tenant's connection at each provider, the live one first. A sign-in that
-- was never finished is not one.
SELECT DISTINCT ON (provider) id::text AS id, platform_tenant_id::text AS tenant_id, provider, scopes, state, reason, expires_at, created_at, updated_at, connected_at
 FROM tenant_connections WHERE account_id=sqlc.arg(account_id)::text::uuid AND platform_tenant_id=sqlc.arg(tenant_id)::text::uuid
 AND state<>'revoked' AND connected_at IS NOT NULL
 ORDER BY provider, (state IN ('active','refreshing')) DESC, created_at DESC;

-- name: OpenAtProvider :many
-- What a tenant has at a provider that is not revoked, unfinished sign-ins
-- only when asked for.
SELECT id::text AS id FROM tenant_connections WHERE account_id=sqlc.arg(account_id)::text::uuid
 AND platform_tenant_id=sqlc.arg(tenant_id)::text::uuid AND provider=sqlc.arg(provider) AND state<>'revoked'
 AND (NOT sqlc.arg(pending_only)::boolean OR state='pending') ORDER BY created_at LIMIT 100;

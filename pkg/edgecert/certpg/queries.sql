-- The apps domains' certificates (ADR-20261103163954 §3). edgednsd is the
-- only writer.

-- name: InsertEdgeTLSCertificate :one
INSERT INTO edge_tls_certificates
    (names, ca, account_uri, serial, sha256, chain_pem, key_sealed, key_kid, not_before, not_after)
VALUES
    (@names::text[], @ca, @account_uri, @serial, @sha256, @chain_pem, @key_sealed, @key_kid, @not_before, @not_after)
RETURNING id;

-- name: NotifyEdgeTLSCertificate :exec
-- Sent inside the insert's transaction, so a listener hears of a row only
-- once it is committed. The payload is the row id.
SELECT pg_notify('edge_tls_certificate', @payload::text);

-- name: NewestEdgeTLSCertificateTerms :one
-- What edgednsd needs to decide on a renewal, without the chain or the key.
SELECT id, account_uri, key_kid, sha256, not_after
FROM edge_tls_certificates
WHERE names = @names::text[] AND ca = @ca
ORDER BY not_before DESC, id DESC
LIMIT 1;

-- name: DeleteEdgeTLSCertificatesExpiredBefore :execrows
DELETE FROM edge_tls_certificates WHERE not_after < @before;

-- name: LiveEdgeTLSCertificates :many
-- What a compute edge may serve: the certificates from ca that are valid
-- now, newest first, with their chains and sealed keys. Every one is
-- returned, not only the newest per set of names, so a row the edge cannot
-- open never hides one it can (ADR-20261107180000).
SELECT id, names, chain_pem, key_sealed, not_before, not_after
FROM edge_tls_certificates
WHERE ca = @ca AND not_before <= now() AND not_after > now()
ORDER BY not_before DESC, id DESC
LIMIT @max::int;

-- name: EdgeTLSCertificateChains :many
-- Every stored chain, expired ones included: the Certificate Transparency
-- watch tells edgednsd's certificates from anyone else's by their keys.
SELECT chain_pem FROM edge_tls_certificates ORDER BY id;

-- name: SandboxPreviewDomainsToOrder :many
-- Verified preview domains of accounts on plans that serve them, with the
-- challenge record delegated, whose certificate is missing, from another CA,
-- sealed to an old recipient or due for renewal, and whose retry wait is over.
SELECT d.id::text AS id, d.account_id::text AS account_id, d.domain, coalesce(c.failures, 0)::integer AS failures
FROM sandbox_preview_domains d
JOIN accounts a ON a.id = d.account_id
LEFT JOIN sandbox_preview_certificates c ON c.domain_id = d.id
WHERE d.verified_at IS NOT NULL AND d.missing_since IS NULL AND d.delegation_ok AND a.plan = ANY(sqlc.arg(plans)::text[])
  AND (c.not_after IS NULL OR c.ca <> sqlc.arg(ca)::text OR c.key_kid <> sqlc.arg(key_kid)::text OR c.not_after < sqlc.arg(renew_before)::timestamptz)
  AND (c.next_attempt_at IS NULL OR c.next_attempt_at <= sqlc.arg(now)::timestamptz)
ORDER BY c.not_after NULLS FIRST, d.created_at
LIMIT sqlc.arg(max)::int;

-- name: PutSandboxPreviewCertificate :execrows
-- Selects from the domain, so a domain deleted during its order stores
-- nothing instead of failing.
INSERT INTO sandbox_preview_certificates
    (domain_id, ca, sha256, chain_pem, key_sealed, key_kid, not_before, not_after)
SELECT d.id, sqlc.arg(ca)::text, sqlc.arg(sha256)::text, sqlc.arg(chain_pem)::text, sqlc.arg(key_sealed)::bytea, sqlc.arg(key_kid)::text, sqlc.arg(not_before)::timestamptz, sqlc.arg(not_after)::timestamptz
FROM sandbox_preview_domains d WHERE d.id = sqlc.arg(domain_id)::text::uuid
ON CONFLICT (domain_id) DO UPDATE SET ca = EXCLUDED.ca, sha256 = EXCLUDED.sha256, chain_pem = EXCLUDED.chain_pem,
    key_sealed = EXCLUDED.key_sealed, key_kid = EXCLUDED.key_kid, not_before = EXCLUDED.not_before, not_after = EXCLUDED.not_after,
    failures = 0, last_error = '', attempted_at = now(), next_attempt_at = NULL;

-- name: FailSandboxPreviewCertificate :execrows
-- Keeps the certificate being served and the CA it came from.
INSERT INTO sandbox_preview_certificates (domain_id, ca, failures, last_error, next_attempt_at)
SELECT d.id, sqlc.arg(ca)::text, 1, sqlc.arg(last_error)::text, sqlc.arg(next_attempt_at)::timestamptz
FROM sandbox_preview_domains d WHERE d.id = sqlc.arg(domain_id)::text::uuid
ON CONFLICT (domain_id) DO UPDATE SET failures = sandbox_preview_certificates.failures + 1, last_error = EXCLUDED.last_error,
    attempted_at = now(), next_attempt_at = EXCLUDED.next_attempt_at;

-- name: NotifySandboxPreviewDomain :exec
SELECT pg_notify('sandbox_preview_domains', sqlc.arg(domain_id)::text);

-- name: ServedSandboxPreviewDomains :many
-- What the control-plane edge answers TLS for: every verified preview domain
-- on a plan that serves them, with its certificate when one is valid.
SELECT d.domain, coalesce(c.ca, '')::text AS ca, coalesce(c.sha256, '')::text AS sha256, coalesce(c.chain_pem, '')::text AS chain_pem,
       coalesce(c.key_sealed, '')::bytea AS key_sealed
FROM sandbox_preview_domains d
JOIN accounts a ON a.id = d.account_id
LEFT JOIN sandbox_preview_certificates c ON c.domain_id = d.id AND c.not_before <= now() AND c.not_after > now()
WHERE d.verified_at IS NOT NULL AND a.plan = ANY(sqlc.arg(plans)::text[])
ORDER BY d.domain;

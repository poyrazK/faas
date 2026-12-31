# ADR-1242: Human browser approval for management MCP promotions

## Status

Accepted. Extends ADR-1240 and ADR-1241.

## Context

Protected environment promotion required a human to copy an API approval token
into an agent tool call. Agents need a review link and a way to resume without
receiving approval credentials or being allowed to approve themselves.

## Decision

On protected apply, start a five-minute device review through apid. A sealed
ticket binds the account, immutable project/source/target environment IDs, exact
promotion preview token, reason and expiry. Render review in the existing
session-authenticated `/cli-auth` surface, so sign-in, MFA, session revocation and
console forwarding remain authoritative. Show release changes and promotion
hash. Escape agent-provided text and require CSRF bound to this account and
request. Rebuild the promotion preview at review and exchange; reject identity,
configuration, qualification or release changes.

Reuse durable `cli_auth_codes` exclusively as an atomic human-claim gate, using
a domain-separated hash of a 256-bit private polling secret. The sealed browser
ticket contains its hash, never the secret. The normal CLI code parser cannot
address this domain, and the review never mints a login key. The public review
link alone cannot exchange approval. Both request and exchange require an
authorized deployment credential and account ownership.

After human claim, apid derives the private approval credential using a keyed
domain-separated MAC. The existing unique approval-token hash ensures repeated
or concurrent exchange returns the same unconsumed approval, with the original
expiry. A consumed or expired approval cannot be recreated. This uses existing
durable primitives without a new table. MemStore enforces the same unique hash
constraint as Postgres.

Review minting bypasses the plaintext idempotency-response cache. A lost mint
response can leave an unused request that expires after five minutes; it cannot
change releases. Approval exchange is retryable through the deterministic
credential and durable unique hash, without storing plaintext secrets in apid.

The MCP bridge returns only `approval_pending`, the review link, expiry, plan ID
and retry interval. It persists private polling material and the resulting
approval in the encrypted plan journal. Retry apply polls once, then resumes
using the original guarded promotion and idempotency key. No human-approval tool
is exposed. Existing manually approved token workflows remain supported.

Run real Codex remote acceptance against an isolated TLS/OAuth bridge with native
browser onboarding, DCR, PKCE, discovery/read calls, durable reconnect, refresh
and revocation. Advance expiration only inside fixture state and a disposable
client profile. Certificate verification stays enabled. CI publishes only public
result reports; private diagnostics and credentials remain local. Allow Codex's
random loopback callback suffix only through an explicit operator-configured
`http://127.0.0.1/callback/*` rule. The wildcard accepts one bounded unreserved
component, and registered callbacks remain exactly bound throughout OAuth.

## Consequences

Closing the review page leaves it pending until its five-minute expiry. Changed
or expired reviews need a new plan. A stable session sealing key is required to
resume the native review across apid restart, alongside bridge encrypted state.
The existing deployment API remains the sole executor of customer intent.
Live-account acceptance and other agent clients remain separate validation.

## Amendment 1 (2026-11-05): automation credentials cannot approve

Bug hunt H70: the protected-environment approval route
(`POST /v1/[orgs/{organization}/]projects/{slug}/environments/{environment}/approvals`)
required only MFA and the deploy-write scope, which a CI key, an OIDC deploy
bearer and an agent's MCP key all carry. The credential that deploys could
approve its own release, so a protected environment had no human gate.

The route now accepts a browser session or an interactive sign-in key: the
dashboard sign-in key (`signup`) or the key `gregale login` mints
(`cli-login`). Every other key is refused with 403 and told to ask a person,
who approves from the dashboard, `gregale login`, or this ADR's browser review.
The MCP login key (`mcp-login`) is refused: an agent holds it. The three
interactive labels are reserved; creating or rotating a key with one of them
is refused with 400, so a CI key cannot pose as a person's sign-in.

Not decided here: recording the approving principal (session or key ID)
and refusing an approval whose principal also applies the promotion, and a
TOTP step-up on the approval itself. Both need the approval row and the CLI
flow to carry the principal; the route keeps today's MFA requirement.

## Amendment 2 (2026-11-06): approvals record the approving credential

Bug hunt H70, second half. A protected-environment approval now records the
credential that gave it in `project_environment_approvals.approved_by_principal`
("session:<id>" or "key:<id>", migration 20261106154818002) and in the
`project.environment.approved` audit event, beside the approving account.

An approval is not refused when the credential that applies the release is the
one that approved it. Since amendment 1 only a person's sign-in approves, and
`gregale deploy` approves and applies with the same person's cli-login key; the
person is the gate. Refusing that pair would block the CLI without stopping CI,
which can no longer approve.

## Amendment 3 (2026-12-29): CI jobs ask for a review too

A CI key cannot approve a promotion into a protected environment (amendment 1)
and the CLI offered no way to ask, so CI could not promote to production.

- `gregale --wait-for-approval environment promote` requests this ADR's review
  when its own approval is refused with 403, prints the link on stderr, polls
  the exchange every five seconds and promotes with the approval it gets.
  Without the flag the refusal names the command.
- The request takes `expires_in_seconds`, from one minute to 24 hours
  (`api.PromotionReviewTTLMin`, `Max`). It stays five minutes when omitted, as
  the MCP bridge sends it; the CLI asks for one hour (`--approval-timeout`).
  A longer link gives no new power: it opens only for a signed-in account that
  may approve, the plan is rebuilt at review, exchange and promotion, and the
  link alone cannot exchange the approval.
- An app's own release approval policy still applies: a policy that forbids
  approving your own release, or needs two approvals, is not met by this
  review in a personal account.

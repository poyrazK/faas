# Platform tenants

A platform tenant represents one of your customers across multiple Gregale apps. It complements the app-local API consumer and tenant-surface resources; it does not replace either one.

## Start a customer platform

`gregale init --template customer-platform --path customer-platform` scaffolds a
Node.js + PostgreSQL document API and local owner tools for customer onboarding,
hash-only credential issuance/rotation, usage lookup, suspension, and resumption.
Template deployment enables verified tenant ingress before serving traffic; the
app scopes every document query by tenant and uses forced PostgreSQL row security
with transaction-local context. Owner credentials remain on the operator machine.
See the [starter README](../cmd/gregale/templates/customer-platform/README.md) for
deployment, the database role contract, retry-safe key journals, and extension points.
The starter includes a monthly billing-review workflow with stable daily
statements and explicit finalization/invoice handoff. Native deployment and
remaining end-to-end acceptance are tracked in the
[reference platform qualification](reference-platform-qualification.md).

Run `make test-customer-platform` with disposable `DATABASE_URL` and
`CUSTOMER_DATABASE_URL` databases to exercise the real PostgreSQL-backed API,
gateway, and Node app with two customers. The gate covers forged headers,
cross-customer CRUD denial, credential replay and rotation, suspension, and
resumption. It does not require KVM or claim VM deployment acceptance.

Create the account-level identity once:

```http
POST /v1/account/platform-tenants
Content-Type: application/json

{"external_ref":"customer-42","name":"Customer 42"}
```

Repeating that request with the same name returns the existing tenant. Link each app's existing consumer with `POST /v1/account/platform-tenants/{id}/consumers` and `{"consumer_id":"…"}`. Link an existing tenant surface with `POST /v1/account/platform-tenants/{id}/surfaces` and `{"surface_id":"…"}`. A consumer or surface cannot belong to two platform tenants, and cross-account IDs return 404. Unlinked resources keep their current behavior.

List account tenants with `GET /v1/account/platform-tenants?limit=100`. Results are ordered newest first by creation time and ID. The legacy `offset` parameter remains available; for a stable traversal while tenants may be added, follow `next_page_token` instead:

```http
GET /v1/account/platform-tenants?limit=100&page_token=<next_page_token>
```

The cursor is exclusive of the last row in the previous page, so newly created tenants do not shift later pages. Do not combine `page_token` and `offset`.

## Onboard a customer across apps

Use one additive, retry-safe operation to register a customer, create or reuse its app-local consumer identities, and create or attach its hostname surfaces:

```http
POST /v1/account/platform-tenants/apply
Content-Type: application/json

{
  "external_ref": "customer-42",
  "name": "Customer 42",
  "dry_run": true,
  "consumers": [
    {"app_id": "<api-app-uuid>", "external_ref": "customer-42", "name": "Customer 42"},
    {"app_id": "<worker-app-uuid>", "external_ref": "customer-42", "name": "Customer 42"}
  ],
  "surfaces": [
    {"app_id":"<api-app-uuid>", "name":"Customer 42 web", "hostnames":["customer42.example.com"]}
  ],
  "surface_ids": ["<optional-existing-surface-uuid>"]
}
```

The response reports `create`, `link`, or `unchanged` for each resource, including hostnames. New hostnames return a TXT record name (`_faas-verify.<hostname>`) and challenge token to publish in DNS. A dry run checks ownership, quota, names, and conflicts without writes; a token for a planned hostname is withheld because it is not yet durable. Remove `dry_run` (or set it to `false`) to apply the entire local database bundle atomically; replaying it returns the same IDs and tokens with `unchanged` actions. A different name, revoked consumer, hostname already claimed by another surface, or resource owned by another tenant returns 409 without partial writes. Missing or cross-account app/surface IDs return 404. Omitted resources are **not** detached or revoked, and a suspended tenant is not silently resumed. Surface declarations require the tenant-surfaces feature flag and a plan that includes surfaces; this flow currently supports `per_host_san` certificates.

Resources created by this account-owner bundle operation are marked `managed_by_platform_tenant` in responses and tenant inventory. Existing consumers or surfaces that are only linked are not adopted, and existing database rows default to unmanaged. Hostnames created by this bundle on an existing surface are marked managed individually. The field is omitted for unmanaged resources; a dry run may show `action: create` without the marker because nothing has been persisted yet. The provenance is used by the read-only preview below to classify removal candidates; it does not delete or detach anything.

For an existing tenant, preview the complete desired bundle with `POST /v1/account/platform-tenants/{id}/reconciliation-plan`:

```json
{
  "consumers": [{"app_id":"<api-app-uuid>","external_ref":"customer-42","name":"Customer 42"}],
  "surfaces": [{"app_id":"<api-app-uuid>","name":"Customer 42 web","hostnames":["customer42.example.com"]}],
  "surface_ids": ["<optional-existing-surface-uuid>"]
}
```

The read-only response is sorted deterministically and includes a `plan_hash` for the normalized desired bundle and current ownership-aware diff. Desired resources report `create`, `link`, or `keep`; omitted managed resources appear as `remove_candidate`, while omitted unmanaged resources appear as `retain_unmanaged`. Hostnames are compared only for surfaces declared in `surfaces`; a `surface_ids` entry links a surface without declaring its hostname set. Planning never mutates state.

To apply exactly the previewed plan, send the same desired bundle and `expected_plan_hash` to `POST /v1/account/platform-tenants/{id}/reconciliation-plan/apply` with an `Idempotency-Key`. The server recomputes the plan under the write transaction; a changed plan returns `409 platform_tenant_plan_stale` with no writes, so fetch a fresh preview and review it again. On success, managed consumers and surfaces are detached from the tenant but not deleted, omitted managed hostnames declared through `surfaces` are removed, and unmanaged resources are retained. Desired creates/links and those detachments/removals commit atomically. Writes require deploy-write scope and recent MFA. See [ADR-354](adr/354-platform-tenant-confirmed-reconciliation-apply.md).

Every successful apply, including a confirmed no-op, returns a `receipt_id` and `applied_at` and stores an immutable receipt in the same transaction as the resource changes. Use `GET /v1/account/platform-tenants/{id}/reconciliations?page_size=50` to find recent receipts, then `GET /v1/account/platform-tenants/{id}/reconciliations/{receipt_id}` to recover the exact plan hash and applied change list after a lost response. Follow the opaque `next_page_token` cursor to walk older pages safely while new reconciliations are being recorded. Receipts contain resource identifiers and resulting actions, but never the submitted desired bundle or hostname challenge tokens. Reads require the account's normal read scope and recent MFA. Receipts remain available until the tenant or account is deleted. See [ADR-362](adr/362-platform-tenant-reconciliation-receipts.md).

## Preview platform-tenant offboarding

Before ending a platform customer's relationship, request a read-only impact summary:

```http
POST /v1/account/platform-tenants/{id}/offboarding-plan
```

The response includes a stable `plan_hash` and counts for active consumer keys and tenant-bound access tokens to revoke, managed consumers and surfaces to detach, managed hostnames to remove, and unmanaged resources to retain. It also shows which delegated policies would be disabled. The preview does not mutate state or return credential material. Offboarding preserves usage, finalized billing statements, reconciliation history, and webhook subscriptions; tenant and app-local customer records are not hard-deleted. The follow-up apply operation uses the hash to reject a preview that became stale. This owner operation requires deploy-write scope and recent MFA. See [ADR-364](adr/364-platform-tenant-offboarding-plan.md).

To confirm offboarding, submit the exact preview hash with a required idempotency key:

```http
POST /v1/account/platform-tenants/{id}/offboarding-plan/apply
Idempotency-Key: <stable-client-operation-id>
```

```json
{"expected_plan_hash":"<plan_hash from preview>"}
```

The apply rechecks the hash while holding the tenant and linked-resource locks. A changed inventory returns `409 platform_tenant_plan_stale` without mutation. A successful transaction suspends the tenant, revokes active consumer keys and tenant-bound tokens, disables delegated policies, detaches only managed consumers and surfaces, removes only managed hostnames, and stores a secret-free receipt atomically. Repeating the request with the same idempotency key replays the original response. Recover the receipt with `GET /v1/account/platform-tenants/{id}/offboardings/{receipt_id}`, or list history from `/v1/account/platform-tenants/{id}/offboardings`. Reads require the account's normal read scope and recent MFA. See [ADR-365](adr/365-platform-tenant-offboarding-apply.md).

Platform owners can configure the domain boundary for downstream hostname self-service:

```http
PUT /v1/account/platform-tenants/{id}/hostname-policy
Content-Type: application/json

{"allowed_suffixes":["customers.example.com"],"max_hostnames":20}
```

The allowlist is disabled by default. A delegated hostname must equal an allowed suffix or be a subdomain of it, and must still pass DNS ownership verification and the normal account/plan quotas. The tenant-wide cap counts hostnames already attached across its linked surfaces; lowering the cap never removes existing hostnames, but prevents adding more until the count is below the new limit. Use `{"allowed_suffixes":[],"max_hostnames":0}` to disable delegation. This policy does not create or remove any surface or hostname. See [ADR-299](adr/299-platform-tenant-hostname-delegation.md).

DNS verification and certificate issuance are asynchronous; the apply operation does not claim they are ready or issue consumer keys. `GET /v1/account/platform-tenants/{id}/activation` reports whether routing is enabled, each hostname is verified, the certificate is issued and unexpired, and every linked surface is active. `ready` is true only when the feature is enabled, the platform tenant is active, at least one linked surface exists, and every linked surface is ready. Certificate and hostname errors remain visible to the account owner for diagnosis. The CLI equivalent is `gregale platform-tenants apply --file customer.json --dry-run`, then repeat without `--dry-run` after inspecting the plan. Use `gregale platform-tenants activation --id <uuid>` for a snapshot or add `--wait --timeout 10m` to poll until ready. Use `--json` for machine-readable output.

## Issue and rotate customer credentials

Before enabling downstream credential self-service, an account owner can set the maximum consumer-key scopes and active keys per linked consumer:

```http
PUT /v1/account/platform-tenants/{id}/credential-policy
Content-Type: application/json

{"allowed_scopes":["read","write"],"max_keys_per_consumer":5}
```

The policy is disabled by default. The only delegable key scopes are `read`, `write`, and `admin`; choose the narrowest set your integration needs. Set `allowed_scopes` to an empty array and the limit to zero to disable tenant-side management. A policy update does not change existing keys. Writes require the account's deploy-write scope and recent MFA, and changes are audited. See [ADR-301](adr/301-platform-tenant-credential-policy.md).

After onboarding, use `POST /v1/account/platform-tenants/{id}/credentials/apply` to issue keys to linked consumers across apps. Generate each `ck_` credential locally with a cryptographically secure generator (or `api.PreparePlatformTenantCredential` in the Go client), save its plaintext in your secret store **before** calling Gregale, and submit only its eight-character prefix and hex SHA-256 digest. Gregale never receives or returns the plaintext in this flow. For example:

```json
{
  "dry_run": true,
  "keys": [{"consumer_id":"<linked-consumer-uuid>","name":"customer-42-v1","prefix":"d34db33f","hash":"<64-hex-character-sha256>","scopes":["read"]}],
  "revoke_key_ids": []
}
```

Preview with `dry_run`, then submit the same bundle without it. Replaying an identical bundle returns `unchanged` and the same key ID. To rotate, use a new name and key, and put the old key ID in `revoke_key_ids`; both changes commit together. If clients need an overlap window, issue the new key first and revoke the old key in a later call. Omitted keys remain active. Each new key spends the consumer key allowance of its app's billing subject, as a key issued on the app's own consumer routes does: once an organization has adopted billing, keys on its apps count toward the organization's plan, whoever runs the tenant ([organization app access](organization-app-access.md)). A bundle that would exceed an allowance returns `403 plan_consumer_key_quota_reached`, naming that subject's plan, without writes; a key revoked in the same bundle frees its slot. A conflicting name/hash or inactive linked consumer returns 409; cross-account or unlinked IDs are not accepted. `GET /v1/account/platform-tenants/{id}/credentials?limit=100&offset=0` lists metadata, including revoked keys, but never plaintext. If you lose the local secret, rotate it—Gregale cannot recover it. See [ADR-236](adr/236-platform-tenant-credential-reconciliation.md) for the security and retry model.

The CLI exposes the hash-only bundle with `gregale platform-tenants credentials-apply --id <uuid> --file keys.json --dry-run` and then without `--dry-run`, and metadata with `credentials-list --id <uuid>`. The file must contain only the request fields shown above; keep plaintext in your own secret store, not in the bundle.

The older app-local key-create endpoint still returns plaintext once, but no longer caches that response for `Idempotency-Key` retries. Repeating that creation with the same name conflicts; use the hash-only tenant flow for retryable multi-app issuance.

`GET /v1/account/platform-tenants/{id}` shows the linked consumers and surfaces. `GET /v1/account/platform-tenants?limit=100&offset=0` pages the registry. `GET /v1/account/platform-tenants/{id}/usage?since=…&until=…` sums durable request, error, and billable-unit facts attributed to that tenant **when each request occurred**, grouped by UTC day and app. Each bucket identifies either a linked `consumer_id` or a verified `surface_id`. Linking a consumer or surface later does not import its earlier traffic. Historical rows and requests from older gateways without a tenant claim remain unassigned; Gregale never guesses their owner from the current link. This is raw usage, not an invoice or a cross-app price quote.

## Let downstream customers manage hostnames and inspect their own activation, usage, and statements

Platform owners can issue a separate tenant-bound credential with only the capabilities the downstream integration needs:

```http
POST /v1/account/platform-tenants/{id}/access-tokens
Content-Type: application/json

{"name":"customer portal","scopes":["platform_tenant:activation:read","platform_tenant:usage:read","platform_tenant:statements:read","platform_tenant:hostnames:manage"]}
```

The response contains an `fp_tenant_` bearer exactly once. Save it in the customer's secret manager; Gregale persists only its SHA-256 hash. The default lifetime is 90 days and the maximum is 365 days. Grant only the scopes each integration needs. Keep names unique among active tokens and issue no more than ten at a time; list metadata with `GET .../{id}/access-tokens` and revoke with `DELETE .../{id}/access-tokens/{token_id}`. Revocation is immediate. These special scopes cannot be added to ordinary account API keys.

With `platform_tenant:activation:read`, the downstream service can call `GET /v1/platform-tenant-self/activation` to read the current readiness of its own linked surfaces, hostnames, and certificates. Tenant identity always comes from the credential, not a caller-supplied tenant ID. The redacted snapshot omits upstream app IDs, DNS challenge material, and raw DNS/certificate errors; the owner-only activation endpoint retains those diagnostics. `ready` follows the same all-linked-surfaces contract as the owner snapshot.

With `platform_tenant:hostnames:manage`, the customer can add a hostname to one of the surfaces listed in that snapshot:

```http
POST /v1/platform-tenant-self/hostnames
Content-Type: application/json

{"surface_id":"<surface-id-from-activation>","hostname":"shop.customer.example.com"}
```

Only pre-linked surfaces are eligible. The hostname must match an owner-configured DNS suffix and both tenant-wide and per-surface plan limits apply. The response gives the `_faas-verify.<hostname>` TXT record and challenge token while it remains unverified; publish the token as its value. Repeating the same request safely returns the existing pending challenge, and a verified hostname response no longer includes the token. DNS verification and certificate issuance remain asynchronous. This scope cannot create surfaces, change policy, remove hostnames, or access another tenant's data. See [ADR-300](adr/300-platform-tenant-self-service-hostnames.md).

The downstream service sends its bearer to `GET /v1/platform-tenant-self/usage?since=…&until=…` or `GET /v1/platform-tenant-self/usage-statements?period_start=…&period_end=…&limit=100&offset=0`. Statement listing returns lightweight summaries of finalized revisions only, newest period/revision first, with `next_offset` when another page exists; `GET /v1/platform-tenant-self/usage-statements/{statement_id}` retrieves one full finalized revision and its line items. Draft, superseded, and other tenants' statements are hidden as not found. Usage also carries `ai_tokens` and an `ai` list (requests, input and output tokens per AI integration and app) for the customer's [AI gateway](ai-gateway.md) calls, never their cost, so a portal can show consumption. No other writes, invoice handoff, activity, or account management are exposed by these tenant-bound scopes. See [ADR-247](adr/247-platform-tenant-self-service.md) and [ADR-284](adr/284-platform-tenant-self-activation.md).

## Let downstream customers change their own plan

Rank the [tenant plans](api-monetization.md#tenant-plans) a customer may
pick for itself; a higher rank is a bigger plan:

```bash
gregale api tenant plan update --plan starter --self-serve-rank 1
gregale api tenant plan update --plan growth --self-serve-rank 2
```

A customer on a ranked plan, or on none, can then move between the ranked
plans in its currency. A customer on a plan you did not rank stays where you
put it. Ranks run 1-20 and are unique per account, and a ranked plan with a
monthly fee or minimum must prorate it (`--prorate-monthly-fees`).

- **Upgrades** apply from the next minute, with the new plan's card, request
  budget and AI limits, and a prorated monthly fee.
- **Downgrades** apply at the start of the next UTC month. Until then the
  customer can cancel by picking its current plan.
- Assigning a plan yourself (`gregale api tenant plan set`) cancels a pending
  downgrade. A customer changes its plan at most 10 times per UTC day
  (`429 platform_tenant_plan_change_limit`).

The customer changes its plan in one of two ways:

- **Its own API.** A tenant token with `platform_tenant:plan:read` calls
  `GET /v1/platform-tenant-self/plan` for its plan, any pending change and the
  offered plans with their [features](api-monetization.md#plan-features). With `platform_tenant:plan:manage` it calls
  `POST /v1/platform-tenant-self/plan-changes` with `{"plan_id":"…"}`.
- **A hosted page.** `gregale api tenant plan link --id TENANT_ID` mints a
  24-hour link to a Gregale page listing the offered plans. Send it in an
  email or show it in your app. Gregale also puts a link in `upgrade_url` on
  the customer's `429 tenant_request_budget_exceeded` and on a
  [plan AI limit](ai-gateway-customer-spend.md) refusal, when a bigger ranked
  plan exists.

Gregale does not take card payments for these plans. Bill the new price
through your statements as for any assignment. See
[ADR-20261219084814](adr/20261219084814-tenant-self-serve-plan-changes.md).

## Let downstream customers rotate their own consumer keys

An owner can separately grant `platform_tenant:credentials:read` for linked-consumer and key metadata, and `platform_tenant:credentials:manage` for key creation, rotation, and revocation. The owner must first enable the tenant's [credential delegation policy](adr/288-platform-tenant-credential-policy.md); it restricts key scopes and the active-key ceiling per consumer. The manage scope never overrides that policy, and revocation stays available after issuance is disabled.

`GET /v1/platform-tenant-self/consumers` returns only consumer IDs, external references, names, and statuses for the bearer tenant. `GET /v1/platform-tenant-self/credentials?limit=100&offset=0` returns key metadata without hashes or plaintext. Use `POST /v1/platform-tenant-self/credentials/apply` with the same hash-only bundle format as the owner API. Generate each key locally, store its plaintext in your own secret manager before sending the prefix and SHA-256 hash, and use the returned metadata to confirm the result. The tenant ID comes from the bearer; IDs linked to another tenant are not accepted. See [ADR-317](adr/317-platform-tenant-self-service-credentials.md).

## Let downstream tenants onboard customer identities

Customer provisioning has its own owner-controlled gate, separate from key-scope delegation. Read or update `/v1/account/platform-tenants/{id}/consumer-provisioning-policy`; updates require recent MFA. The policy is disabled by default. Enabling it requires a per-tenant active-customer cap, and disabling it requires a zero cap. An owner may also mint the tenant-bound `platform_tenant:consumers:manage` capability; it cannot be used as an account-wide API key.

With that capability, call `POST /v1/platform-tenant-self/consumers` with `surface_id`, `external_ref`, and `name`. The selected surface must already be active and linked to the bearer tenant; app and tenant IDs are never accepted. Creation and cap enforcement are atomic. An identical retry returns the existing identity, while an existing unlinked or conflicting identity is not adopted. The response omits app and account metadata. See [ADR-334](adr/334-platform-tenant-consumer-provisioning-policy.md) and [ADR-293](adr/293-platform-tenant-self-service-customers.md).

To offboard customers, call `POST /v1/platform-tenant-self/consumers/revoke` with 1-100 unique `consumer_ids` from that tenant's customer listing. Gregale validates the entire batch before changing anything, then revokes each identity and its active keys atomically. A mixed-tenant, unlinked, or unknown ID returns the same not-found response without partial cleanup. Revocation remains available when new-customer provisioning is disabled or the tenant is suspended; a repeated request is safe and reports zero newly revoked keys. See [ADR-335](adr/335-platform-tenant-self-service-customer-offboarding.md).

For customer onboarding across multiple apps, call `POST /v1/platform-tenant-self/consumers/apply` with one stable `external_ref`, a display `name`, and 1-100 unique `surface_ids` from this tenant's active activation inventory. Gregale derives app IDs from those linked surfaces, and a batch may include at most one surface per app. It creates one app-local customer identity per app in a single all-or-nothing operation; the owner-controlled policy and active-customer cap apply to the batch as a whole. Set `dry_run: true` to check policy, limits, and conflicts and preview `create`/`unchanged` actions without mutation or planned IDs. Exact retries are unchanged and remain valid if the owner later disables new provisioning. This endpoint does not issue keys; apply credentials separately after reviewing the plan. See [ADR-336](adr/336-platform-tenant-self-service-multi-app-onboarding.md).

```http
POST /v1/platform-tenant-self/consumers/apply
Authorization: Bearer <tenant-token>
Content-Type: application/json

{"external_ref":"customer-42","name":"Customer 42","surface_ids":["<surface-a>","<surface-b>"],"dry_run":true}
```

After reviewing the per-surface preview, send the same request with `dry_run` omitted to commit the bundle. The apply rechecks current policy, cap, surface links, and identity conflicts; a changed condition fails without creating a partial set.

## Control customer requests across apps

After every gateway is upgraded, set an optional shared admission budget:

```http
PUT /v1/account/platform-tenants/{id}/request-budget
Content-Type: application/json

{"max_requests_per_minute":1000,"max_requests_per_day":50000}
```

`GET` on the same path returns the ceilings, admitted-request counters for the current UTC minute and day, and their reset times. Both fields are required on `PUT`; zero disables that dimension, and both zero means no active budget. There is no default ceiling. The configured safety maxima are 1,000,000 per minute and 100,000,000 per day. Counts combine linked consumer-key traffic and verified tenant-surface traffic across every app. Requests on unrelated app domains or independent JWT identities without a platform tenant are outside this policy.

One admitted request consumes one unit even if its guest later fails. The gate runs after ordinary app/account limits but before request buffering or waking an instance. At the ceiling, Gregale returns `429 tenant_request_budget_exceeded`, `Retry-After`, and `x-faas-rate-limit-scope: platform-tenant`; rejected requests are not billed. When the customer may move to a bigger plan [it picks itself](#let-downstream-customers-change-their-own-plan), the body carries `upgrade_url`. If the authoritative counter cannot be checked, tenant-attributed traffic returns `503 tenant_request_budget_unavailable` rather than relying on a replica-local fallback. This is an admission control, not an exact monetary spend cap or an invoice. See [ADR-240](adr/240-platform-tenant-request-budgets.md).

## Triage one customer's request activity across apps

Use the account-scoped activity view to inspect recent retained debugger evidence for a customer:

```http
GET /v1/account/platform-tenants/{id}/activity?since=24h&status=503&limit=100
```

Optionally filter by `app_id` and continue with the opaque `next_cursor`. The endpoint is gated by the account's debugger plan and clamps its lookback to plan retention. Each row identifies its app and includes safe diagnostic metadata such as route template, status, latency bucket, deployment, and request/trace ID when present. Publisher-collapsed rows include a `count`; page totals weight by that count. This is sampled, retention-bound diagnostic evidence—not a complete request log, billing ledger, or guarantee that every failed request was captured. Request/response bodies, headers, and credentials are never exposed. See [ADR-246](adr/246-platform-tenant-request-activity.md).

The equivalent CLI is `gregale platform-tenants activity --id <tenant-uuid> --since 24h --status 503`; use `--cursor <next_cursor>` to page through results. Add `--json` when a support workflow needs machine-readable output.

## See one customer in one place

The customer overview puts a tenant's identity, billing, usage, estimated
cost and margin, issues and timeline for one UTC month on one page. It is
internal while it is being built (ADR-20261209093623):

```sh
gregale api tenant overview --external-ref customer-42
gregale api tenant overview --id <tenant-uuid> --month 2026-11 --json
```

```http
GET /v1/account/customers/{tenant-uuid}
GET /v1/account/customers/ref:customer-42?month=2026-11
```

- **Identity:** linked consumers and surfaces, and the tenant plan in effect
  (flag rules can target it as `gregale.tenant_plan`, see [flags](flags.md)).
- **Billing:** the current revision of the month's statement; revenue sums
  the statements in the tenant's currency.
- **Usage:** requests, errors, compute time and response bytes per app.
- **Cost:** an estimate, not a bill. Each app's Gregale cost for the month
  (the same figure as `GET /v1/account/financial/costs`) plus a share of
  your plan fee is shared by the customer's execution time over the app's
  total request time. The plan fee is prorated to the part of the month
  that has passed (the whole fee for a closed month) and split between apps
  by their compute use; `cost.plan_fee_millicents` shows the customer's
  part. Execution time includes requests that were not billed to the
  customer (platform failures, gateway refusals, MCP protocol overhead),
  since they still ran on your plan. Apps with no recorded request time are
  listed in `unshared_apps` and left out. AI gateway calls attributed to the
  customer add their cost on top (`cost.compute_cost_millicents` and
  `cost.ai_cost_millicents` split the total; method
  `app_cost_by_execution_share_plus_plan_fee_plus_ai_gateway_plus_agent_compute_v4`).
  **Margin** is revenue minus cost, shown only when both are in the same
  currency. To hear about customers that cost more than they pay, see
  [negative margin alerts](alerts.md#negative-margin-alerts).
- **AI:** requests, tokens and USD cost of the customer's AI gateway calls
  this month, per integration and calling app (see
  [AI gateway: spend per customer](ai-gateway.md)). The ranking shows
  `ai_tokens` and `ai_cost_millicents` per customer.
- **Issues:** issues whose events were verified to this customer this month,
  with this customer's event count, and issues linked to the customer (see
  below) that are open or resolved this month, marked `linked`.
- **Health:** per app, the customer's error rate next to the app's from
  every caller, and its compute time per request next to the app's request
  time per request. The verdict is `worse` when the customer's error rate is
  at least 1% and at least twice the app's, `ok` otherwise, and `unknown`
  with fewer than 20 requests on either side.
- **Flags:** every enabled flag in every project environment, evaluated for
  the customer and its tenant plan (`gregale.tenant_plan`), as
  `gregale flag inspect --customer-id` gives it. Variant flags that split
  traffic are marked as experiments. A flag is marked `conditional` when a
  rule up to the one that decided needs something only a request has (a
  subject, a per-user rollout, or an attribute other than the tenant plan),
  so the customer's users may see another value.
- **Timeline:** issues first seen and resolved, deployments of the apps the
  customer used, plan changes and finalized statements, newest first, with
  at most 100 entries. It also shows the customer's own records (an entry's
  `kind` is the record's: `platform_tenant.status_changed`,
  `product.customer.plan_changed` and the rest of those two families, up to
  100 a month) and SLO burn alerts on the apps it used (`slo.burn_started`,
  `slo.burn_ended`; `slo_burn_rate` and `slo_budget_burn` rules, up to 50).
  A record shows its app, plan or status, never who made the change.
- **Users:** for apps behind a JWT rule that resolves this customer, each
  app's distinct end users (`users`) and those with a failed request
  (`affected_users`), counted by the token's `sub`. Gregale never stores a
  `sub`: the gateway sends only its SHA-256, and apid keeps an HMAC of that
  under a key private to your account (stored encrypted; only apid opens it),
  for 90 days.

To see one end user's requests per app, pass their `sub`. The CLI sends
only its SHA-256 as `user_hash`; the API takes the same hash:

```sh
gregale api tenant overview --external-ref customer-42 --user user_2b9f
```

```http
GET /v1/account/customers/ref:customer-42?user_hash=<hex sha256 of sub>
```

Rank every customer for a month by open issues (`impact`, the default),
`cost`, `margin` (lowest first; customers with no statement last),
`revenue` or `requests`:

```sh
gregale api tenant ranking list --sort margin --limit 20
```

```http
GET /v1/account/customers?sort=margin&month=2026-11&limit=20
```

A ranking reads at most 1,000 customers and says `truncated` when the
account has more.

A part that could not be read is named in `unavailable` instead of being
shown as empty.

### Spot customers in trouble with a health score

Every hour Gregale scores each customer from 0 to 100 and puts it in a band:
`healthy` (70 and up), `at_risk` (40 to 69) or `critical` (below 40). A
customer with no requests in 14 days and no billing signal is `unknown`. The
score is internal while it is being built (ADR-20261220191127).

The score starts at 100 and loses points for each reason. The rules are the
same for every account:

| Reason | When | Points |
|---|---|---|
| `usage_down` | Requests in the last 7 days against the 7 before: down 25%, down 50%, or stopped | 15, 30, 40 |
| `errors_worse` | An app where the customer's error rate is at least twice the app's | 20 |
| `open_issues` | Open issues that reached the customer | 5 each, at most 15 |
| `limits_hit` | An [AI limit](ai-gateway-customer-spend.md) or the customer's request budget refused its calls in the last 7 days | 10 |
| `negative_margin` | The customer cost you more than it paid, this month or last | 15 |
| `invoice_overdue` | An exported statement is unpaid past its due date | 25 |
| `trial_ending` | A trial ends within 3 days and no plan was assigned since it started | 10 |
| `suspended` | The customer is suspended | score 0 |

```sh
gregale api tenant overview --external-ref customer-42   # score, reasons
gregale api tenant ranking list --sort health            # lowest score first
```

The overview's `health_score` carries the score, band, reasons and one point
per day for the last 30 days (`trend`). The ranking carries each customer's
`health` and accepts `sort=health`; customers without a score come last.

Two [events](events.md) on source `gregale.customers` let a workflow or
subscription act on a change: `customer.health_band_changed` when the band
moves, and `customer.health_dropped` when the score falls 20 points or more
below its highest daily score of the last 7 days. Each fires at most once per
customer per UTC day, and a customer's first score fires neither. The
`customer-health-slack` workflow starter posts each band change to Slack:

```sh
gregale workflow stored init --template customer-health-slack
```

A customer can read its own score with a tenant token that holds
`platform_tenant:health:read`:

```http
GET /v1/platform-tenant-self/health
```

That score leaves out `negative_margin`, so the customer never learns your
costs and its score can be higher than the one you see. It has no trend.

### Find customers who want a bigger plan

When a customer asks for more than it bought, Gregale refuses the request and
counts it. A customer that keeps being refused is an upgrade signal. The
signals are internal while they are being built (ADR-20261223121500).

| Kind | What the customer reached |
|---|---|
| `feature` | A path that needs a [feature](api-monetization.md#plan-features) its plan does not include |
| `requests_minute`, `requests_day` | Its request budget |
| `ai_tokens`, `ai_cost` | A daily [AI limit](ai-gateway-customer-spend.md); counted once per integration and day |
| `spend_cap` | Its monthly spend cap |

A customer is a signal when it was refused on at least 2 of the last 7 UTC
days, or at least 20 times in one of them. Refusals from before its current
plan started do not count, nor do refusals by a limit you have since raised or
removed, or of a feature the customer now has or no route needs any more. A
request that lacks several features counts once, and every one of them is
listed. An overdue invoice is not a signal, and a customer that is suspended
or has a plan change scheduled never is one.

```sh
gregale api tenant ranking list --sort upgrade           # who wants more
gregale api tenant overview --external-ref customer-42   # what, and which plan
```

The overview's `upgrade_signal` lists what the customer was refused and
`suggested_plan`: the smallest self-serve plan that would have allowed all of
it. It is `null` when none would, for example when the customer is on your
biggest plan. A spend cap is the customer's own limit, so no plan is suggested
for it, nor for an AI limit you set on the customer itself.

The ranking carries each refused customer's `upgrade_signal` and accepts
`sort=upgrade`: signals first, most refusals first. It always covers the last
7 days, whatever month you rank.

The `customer.upgrade_signal` [event](events.md) on source
`gregale.customers` fires at most once per customer per UTC day, and only when
the customer was refused again since the last one. The `customer-upgrade-slack`
workflow starter posts it to Slack:

```sh
gregale workflow stored init --template customer-upgrade-slack
```

Counts reach these views within about 15 seconds, and signals are checked
hourly. They are for finding customers to talk to, not for billing. On a
customer's own hostname every visitor counts as that customer, crawlers
included.

### Email customers when something needs their attention

Gregale can email a customer when its trial is about to end, a statement is
overdue, its plan is too small or its health drops. The emails go out through
your own Auth app, so they carry your sender and your email template. This is
internal while it is being built (ADR-20261224150000).

| Trigger | Sent when |
|---|---|
| `trial_ending` | The trial ends within 3 days and no plan was assigned since it started |
| `statement_overdue` | An exported statement is unpaid past its due date |
| `upgrade` | The customer is an [upgrade signal](#find-customers-who-want-a-bigger-plan) and a self-serve plan would help |
| `health_drop` | The customer's [health score](#spot-customers-in-trouble-with-a-health-score) dropped 20 points or more, today or yesterday |

When several apply, the first in this order that is on is used. A suspended
customer is told only about an overdue statement.

#### Set it up

You need a [Gregale Auth](application-auth.md) app with an email provider,
and its organizations must be
[your customers](#make-auth-organizations-your-customers). A customer in no
linked organization cannot be mailed.

1. Put your company's **postal address** in the `customer_update` email
   template. Laws on commercial email, such as CAN-SPAM in the United States,
   ask for one in every such email, and Gregale does not add it for you:

   ```sh
   gregale auth emails set shop-auth customer_update --body-file customer-update.txt
   gregale auth emails preview shop-auth customer_update --send-to you@example.com
   ```

   Keep `{{body}}` in the file: it is where the text and the stop link go.

2. Make an admin key that can send these emails and nothing else, and store
   it. Gregale seals the key and never shows it again:

   ```sh
   gregale auth admin-key create shop-auth --scopes members:notify
   gregale api tenant outreach connect --app shop-auth
   ```

3. Turn on a trigger as `draft`, so that you approve each email:

   ```sh
   gregale api tenant outreach set --trigger trial_ending --mode draft
   gregale api tenant outreach get
   ```

#### Approve drafts

Customers are checked every hour. A draft waits up to 7 days, and one about a
trial until the trial ends:

```sh
gregale api tenant outreach list --status draft
gregale api tenant outreach read --message MESSAGE_ID      # the text as it would be sent
gregale api tenant outreach approve --message MESSAGE_ID
gregale api tenant outreach dismiss --message MESSAGE_ID
```

An approved email goes out within about a minute. Its reason is checked again
just before that, so a customer that has paid or picked a plan in the meantime
is not mailed. Dismissing a draft also stops emails with that trigger to that
customer for 30 days.

When you trust a trigger, `--mode auto` sends without asking. `--mode off`
stops it and cancels what is still waiting.

#### Write your own text

`--title` and `--body-file` replace the built-in text; `--default-text` brings
it back. A text can use `{{customer}}`, and these where the trigger has them:

| Trigger | Also has |
|---|---|
| `trial_ending` | `{{date}}`, `{{link}}` |
| `upgrade` | `{{plan}}`, `{{link}}` |

`{{link}}` opens the customer's [plan page](#let-downstream-customers-change-their-own-plan)
for 7 days, and only the body can use it. A customer that cannot pick a plan
itself has no link, so an ending trial then uses the built-in text that asks
it to contact you.

#### How often a customer is mailed

- At most one of these emails in 7 days. An ending trial does not wait for
  that, but it counts for the emails after it.
- The same trigger at most once in 30 days.
- A send that may have arrived counts as sent.

Each email goes to the organization's owners and admins and ends with a stop
link. Whoever opens it and confirms stops all four triggers for the whole
organization. You can do the same, and only you can undo it. Allow a customer
that stopped the emails itself only when it agrees:

```sh
gregale api tenant outreach stop --id <tenant-uuid>
gregale api tenant outreach allow --id <tenant-uuid>
```

#### See what was sent

The customer overview's `outreach` part has the customer's latest emails, who
stopped them and why it cannot be mailed. `outreach list` covers every
customer. An email that was not sent has a `reason`:

| Reason | What to do |
|---|---|
| `no_organization` | Link the customer's organization, and check that it has an owner or admin |
| `no_key`, `key_refused` | Store a new key with `outreach connect` |
| `rejected`, `retry_exhausted` | Check that the Auth app runs and has an email provider |
| `cause_gone`, `too_soon`, `opted_out`, `trigger_off` | Nothing: the email was no longer right to send |

After a failure Gregale waits 24 hours before it tries that trigger for the
customer again, or until you store a new key.

```http
GET    /v1/account/customer-outreach
PUT    /v1/account/customer-outreach/triggers/{trigger}   {"mode":"draft","title":"","body":""}
PUT    /v1/account/customer-outreach/keys/{app}           {"key":"..."}
DELETE /v1/account/customer-outreach/keys/{app}
GET    /v1/account/customer-outreach/messages?status=draft&tenant_id={tenant-uuid}
GET    /v1/account/customer-outreach/messages/{message-id}
POST   /v1/account/customer-outreach/messages/{message-id}/approve
POST   /v1/account/customer-outreach/messages/{message-id}/dismiss
PUT    /v1/account/platform-tenants/{tenant-uuid}/outreach-stop
DELETE /v1/account/platform-tenants/{tenant-uuid}/outreach-stop
```

A trigger's `PUT` replaces its whole setting: without `mode` it becomes
`draft`, and without `title` or `body` the built-in text is used.

### Link an issue to the customers it hurt

Link an issue to customers so that, when it is resolved, a workflow can
tell them it is fixed. `--affected` links every verified customer the issue
has hurt so far, most events first; `--customer` names one by tenant UUID or
`ref:<external_ref>` and repeats:

```sh
gregale debug issue customers link --app my-api --issue <issue-uuid> --affected
gregale debug issue customers link --app my-api --issue <issue-uuid> --customer ref:customer-42
gregale debug issue customers list --app my-api --issue <issue-uuid>
gregale debug issue customers unlink --app my-api --issue <issue-uuid> --customer ref:customer-42
```

```http
GET    /v1/apps/my-api/issues/{issue-uuid}/customers
POST   /v1/apps/my-api/issues/{issue-uuid}/customers   {"customers":["ref:customer-42"],"affected":true}
DELETE /v1/apps/my-api/issues/{issue-uuid}/customers/ref:customer-42
```

Linking needs deploy-write permission and MFA. Links belong to the issue a
merged group shows (the canonical issue) and stay when the issue reopens.
An issue holds at most 100 linked customers (`IssueCustomerLinksMax`): a
`--customer` link that would pass that links nothing and answers `409`
with the limit, and `--affected` links as many as fit and reports the rest
as `skipped`. Linking a linked customer again changes nothing.

When the issue resolves, the `gregale.issues` `issue.resolved` event carries
`linked_customers`: each customer's tenant `id` and `external_ref`, and for a
customer that is an [Auth organization](#make-auth-organizations-your-customers)
its `auth_app_id` and `auth_org_id`, never a name. A customer unlinked before
the issue resolves is left out. The `issue-resolved-notify-customers` workflow
starter mails those organizations' owners and admins through your Auth app
([customer updates](application-auth.md#customer-updates)):

```sh
gregale workflow stored init --template issue-resolved-notify-customers
```

## Make Auth organizations your customers

If your users sign in with [Gregale Auth](application-auth.md), each of its
organizations can be a platform tenant, so usage, issues and the overview
follow your customers without a separate sign-up step. This is internal
while it is being built (ADR-20261209093623):

```sh
gregale auth config shop-auth --link-customers on
gregale auth status shop-auth
```

```http
PUT    /v1/apps/shop-auth/auth-customers
GET    /v1/apps/shop-auth/auth-customers
DELETE /v1/apps/shop-auth/auth-customers
```

- Linking turns on the app's lifecycle and organization events and restarts
  it. Every existing organization, then each new one, becomes a tenant whose
  external reference is the organization's ID and whose name is its slug.
- A deleted organization suspends its tenant; the tenant and its history
  stay. Deletion is final.
- A tenant the link did not make is never adopted. If a tenant already uses
  the organization's ID as its external reference, the organization is
  reported as `conflict`. At the plan's tenant limit it is `over_limit`; free
  room, then run `--link-customers off` and `on` again to retry it.
- `gregale auth status` prints the counts and names the organizations that
  could not become tenants. The API lists at most 100 organizations, those
  that need you first, and counts all of them.
- `--link-customers off` stops further changes. Tenants stay, and linking
  again resumes with them.
- A change that cannot be applied makes the event's publish fail with 503,
  so the Auth app retries it with the same key; nothing is half-applied.

To attribute each request to the organization's tenant, require the Auth
app's tokens on your app with `--customers auth-orgs` (it needs
`gregale auth config shop-auth --org-claims on`, so tokens carry `org_id`):

```sh
gregale edge-rules create my-api --kind jwt --jwt-auth shop-auth --customers auth-orgs
```

This is `--jwt-platform-tenant-external-ref-claim org_id` with
`--jwt-platform-tenant-unresolved pass`. A verified token whose organization
has no tenant yet (its event is still on the way) passes **unattributed**
instead of failing with `403 platform_tenant_identity_rejected`, and is
counted as `gateway_edge_rule_match_total{kind="jwt",outcome="customer_link_pending"}`.
So does a token that acts in no organization. A suspended tenant (a deleted
organization) is still refused. Tenant prices and caps apply once the tenant
exists. Rules without `pass` keep rejecting unknown customers.

## Consolidate usage across apps

Set an optional customer-specific request price that applies across every app attributed to one platform tenant:

```http
POST /v1/account/platform-tenants/{id}/rate-cards
Content-Type: application/json

{"currency":"EUR","price_millicents_per_unit":1500,"effective_from":"2026-10-01T00:00:00Z"}
```

`GET .../{id}/rate-cards` lists the immutable versions in effective-time order. If `effective_from` is omitted, Gregale uses the next UTC minute. Each tenant uses one currency; a new card conflicts if that customer already has a different currency. From the effective minute onward, the tenant price overrides each app's rate card for this customer's billable request units. Earlier minutes continue using their app's rate card, so a period spanning two currencies cannot be finalized. Customers without a tenant rate card keep the existing per-app pricing behavior. Statement lines record either `platform_tenant_rate_card_id` or `rate_card_id` as the exact price source; finalized revisions are never rewritten, and late usage remains an additive adjustment. This prices the amount your customer is charged, not Gregale's compute or infrastructure cost.

A tenant card can also carry `included_units_per_month` (free requests) or a graduated `tiers` ladder, counted across all of the customer's apps in minute order through each UTC month. While such a card prices a period, statements must cover exactly one calendar month (422 otherwise), and `effective_from` cannot be in the past. Late usage after finalization re-prices the whole month: the adjustment revision's lines are the difference from the finalized lines, one line per price, so free units and each ladder step have their own lines. A line can be negative when late usage moves free units or a cheaper step to an earlier minute; the revision total never is (409 if re-pricing would bill less). Minutes a tenant card prices no longer need flat app cards; a minute only an app card with free requests, tiers, route weights, or a plan would price still returns 422. See [ADR-975](adr/975-platform-tenant-allowances-and-tiers.md).

### Bill AI gateway use to the customer

A USD request card can also bill the customer's [AI gateway](ai-gateway.md) use, at what the calls cost you plus a markup:

```http
POST /v1/account/platform-tenants/{id}/rate-cards
Content-Type: application/json

{"currency":"USD","price_millicents_per_unit":1500,"ai_markup_basis_points":2000}
```

`ai_markup_basis_points` runs from 0 (at cost) to 100,000 (11 times cost); 2000 is 20%. While that card is the tenant's request card in force, each statement adds one line per AI integration and calling app: `ai_integration_id` names the source, `billable_units` are input plus output tokens, the price is 0, and `amount_millicents` is the calls' provider cost × (10,000 + markup) / 10,000, rounded half up once per line. The statement shows tokens and the marked-up amount, never your cost. AI cost is in USD, so another currency answers 422 rather than converting, and the card cannot be backdated: AI use from minutes no markup priced is never billed later. A newer request card without the field stops AI billing from its effective minute; cards of other units don't affect it. AI lines follow the statement rules above: late AI use after finalization becomes an adjustment revision, and billing runs include a tenant whose only usage is AI. CLI: `gregale platform-tenants rate-card-create --id <tenant> --currency USD --price-millicents 1500 --ai-markup-basis-points 2000`. Only tenant cards bill AI; app consumer cards and tenant plans don't ([ADR-20261212122309](adr/20261212122309-ai-spend-per-customer.md)).

Create a statement for an explicit UTC-minute period; when no tenant rate card is effective for a minute, its app's versioned API-consumer rate card is used:

```http
POST /v1/account/platform-tenants/{id}/usage-statements
Content-Type: application/json

{"period_start":"2026-09-01T00:00:00Z","period_end":"2026-10-01T00:00:00Z"}
```

The draft exposes compact invoice lines grouped by app, tenant-attributed consumer, surface, or JWT rule, and effective rate-card version. Each line carries its units and amount plus `window_start` (the earliest included minute) and exclusive `window_end` (one minute after the latest included minute); gaps within that span may have no usage. Exactly one of `consumer_id`, `surface_id`, or `jwt_authorization_rule_id` identifies the source. Gregale retains the immutable minute-level billable-unit coverage privately for exact additive adjustments; it does not expose that internal evidence as invoice rows. A request on a verified, active, linked customer hostname without a consumer key is surface usage; a linked key is consumer usage and is counted only once. A key belonging to a different or unlinked tenant is rejected on that hostname. Other anonymous app domains and independent JWT traffic without a tenant-surface hostname are not attributed to a platform tenant. Public traffic to a customer hostname may become that customer's billable usage, so configure the app's versioned rate card deliberately and review drafts before handoff. The total is in one currency; mixed-currency apps return 422 rather than an invented converted total. Usage without an effective card remains explicitly unpriced and prevents finalization. Periods are at most 90 days, with no invoice-line count ceiling. A period with no new billable usage does not create an empty statement.

Use `GET /v1/account/platform-tenants/{id}/usage-statements?period_start=…&period_end=…` for all revisions, or `GET .../usage-statements/{statement_id}` for one snapshot. `POST .../{statement_id}/finalize` freezes the billable lifecycle once every unit is priced in a single currency. `POST .../{statement_id}/handoff` with `{"external_invoice_id":"your-invoice-123"}` records one provider-neutral receipt for your billing system; `GET` on the same path retrieves it. Gregale does not collect payment. A handoff conflicts if the same app consumer has already had an overlapping app-local statement handed off (or vice versa), and the same external invoice ID cannot be used on both paths.

If rates or usage change while a draft is open, repeating create makes a new snapshot revision and marks the old draft `superseded`; unchanged drafts replay. A superseded draft cannot be finalized or handed off. If more events are delivered **after finalization**, repeat the original create request. Gregale returns the next revision containing **only the new units**, which can be finalized and handed off as an explicit adjustment. Repeating without new units returns the latest existing revision. Prior lines, prices, and external invoice references are never edited. These statements use event-time tenant attribution, not current consumer or surface links. See [ADR-238](adr/238-cross-app-platform-tenant-statements.md) and [ADR-239](adr/239-platform-tenant-surface-usage.md) for the overlap and reconciliation boundaries.

App-local consumer statements (`POST /v1/apps/{slug}/consumers/{consumer_id}/usage-statements`) follow the same revision rules: each response carries a `revision`, a changed draft becomes `superseded`, and late usage after finalization becomes an adjustment revision of the same period that can be handed off with its own external invoice ID. A request that ends in a 5xx before your app sends any response byte is a platform failure, so it is counted in usage and errors but carries no billable unit. A 5xx your app returns is still billable. See [ADR-949](adr/949-app-consumer-statement-revisions-and-platform-failure-billing.md).

Subscribe your billing service to finalized revisions at the tenant level so a customer spanning apps produces one event, not one callback per app:

```http
POST /v1/account/platform-tenants/{id}/webhooks
Content-Type: application/json

{
  "target_url": "https://billing.example.com/gregale/events",
  "webhook_secret": "<secret-from-your-secret-manager>",
  "delivery_format": "cloudevents"
}
```

Omitting `event_filter` preserves the existing `platform_tenant.statement.finalized` subscription. Select `platform_tenant.hostname.verified`, `platform_tenant.surface.certificate.changed`, `platform_tenant.surface.deployment.changed`, `platform_tenant.customer.linked`, `platform_tenant.customer.offboarded`, and/or `platform_tenant.reconciliation.applied` for lifecycle and reconciliation updates; one receiver may subscribe to all seven lifecycle events and explicitly opt into `operation.effect` for [managed operation deliveries](managed-operation-effects.md). The filter is immutable after creation, so create a replacement subscription to change it. Subscriptions use your plan's shared account webhook quota. The target must pass Gregale's HTTPS and egress checks. Store your secret before submitting it; Gregale returns only a masked value. The default `json` format remains available, while `cloudevents` sends a CloudEvents 1.0 structured event whose `source` is `urn:gregale:platform-tenant:<uuid>` and whose `data` contains the event payload and stable tenant `external_ref`.

`platform_tenant.hostname.verified` is emitted only when a hostname on a surface explicitly linked to that platform tenant transitions from unverified to DNS-verified. It includes the tenant and surface IDs, surface name, app ID, hostname ID and name, stable `external_ref`, and verification timestamp. It never includes the DNS challenge token. This records proof of DNS control only; certificate issuance and hostname routing are separate lifecycle steps. Gregale enqueues the event in the same database transaction as the verification transition, once per subscription and hostname. Events are not backfilled for hostnames verified before subscription creation. Statement events likewise enqueue transactionally, once per subscription and statement revision. Webhook delivery is retryable and at-least-once, so deduplicate using the CloudEvents `id` / `X-Faas-Delivery-Id` and verify `X-Faas-Webhook-Signature` with the configured secret.
`platform_tenant.surface.certificate.changed` is emitted for each certificate-state transition on a surface explicitly linked to that platform tenant. The payload includes the tenant and surface identity, `cert_state`, recorded `cert_not_after` (nullable), and transition time. It excludes provider error text, certificates, and private keys; use the activation snapshot for current diagnostics. A delivery is inserted in the same database transaction as the state transition, once per subscription and transition. There is no backfill for transitions that happened before the receiver was created. This event reports certificate lifecycle only; it does not assert that the tenant is active or that every route is ready. Webhook delivery is retryable and at-least-once, so deduplicate using the CloudEvents `id` / `X-Faas-Delivery-Id` and verify `X-Faas-Webhook-Signature` with the configured secret.

`platform_tenant.surface.deployment.changed` is emitted when a deployment for an explicitly linked surface transitions to `live` or `failed`. The payload includes tenant and surface identity, the deployment revision, outcome, start time, and transition time; it omits app/deployment IDs, source metadata, logs, and raw errors. A failed latest attempt does not mean that an older deployment is not still serving. Events are enqueued transactionally, are not backfilled, and are delivered at-least-once; deduplicate using the CloudEvents `id` / `X-Faas-Delivery-Id` and verify `X-Faas-Webhook-Signature` with the configured secret.

`platform_tenant.customer.linked` is emitted when an active app-local customer identity is created for or linked to the platform tenant. `platform_tenant.customer.offboarded` is emitted only when a linked identity transitions from active to revoked. Multi-app customers produce one event per app-local consumer; join them with `customer_external_ref` while `consumer_id` and `app_id` identify the specific app identity. Both payloads include the platform tenant ID/reference, customer external reference/name/status, and transition time, but never credentials or hashes. Events are inserted with the identity transition, delivered at-least-once, and are not backfilled; deduplicate with the CloudEvents `id` / `X-Faas-Delivery-Id` and verify `X-Faas-Webhook-Signature`.

`platform_tenant.reconciliation.applied` is emitted for every successful confirmed reconciliation, including an already-converged no-op. Its payload contains the tenant ID and stable external reference, receipt ID, plan hash, apply timestamp, and change count—not the submitted desired bundle or full change list. Gregale inserts the delivery with the immutable receipt in the apply transaction, so a failed or stale plan cannot emit a success event. Fetch the receipt detail to recover the exact applied changes. Delivery is at-least-once and not backfilled; deduplicate with the CloudEvents `id` / `X-Faas-Delivery-Id` and verify `X-Faas-Webhook-Signature`. See [ADR-363](adr/363-platform-tenant-reconciliation-applied-webhook.md).

Use `GET /v1/account/platform-tenants/{id}/webhooks` to manage subscription IDs, `PATCH` or `DELETE /{webhook_id}` to update or remove one, and `POST /{webhook_id}/rotate-secret` to rotate its signing key. `GET /{webhook_id}/deliveries` lists durable delivery attempts newest first; retry a dead delivery with `POST /{webhook_id}/deliveries/{delivery_id}/retry`. New subscriptions do not backfill statements that were already finalized. See [ADR-245](adr/245-platform-tenant-statement-webhooks.md).

New gateways keep unacknowledged usage in a local fsynced outbox and replay it after apid outages or restarts; disabling the optional request debugger no longer disables usage recording. Operators should monitor `gateway_consumer_usage_outbox_pending_records`, `_pending_bytes`, `_failures_total`, and `gateway_consumer_usage_delivery_failures_total`. Do not remove the spool to clear a backlog. This improves delivery after an event reaches the gateway exit funnel, but a crash before that event is fsynced can still miss a served request; see [ADR-234](adr/234-durable-consumer-usage-delivery.md) before using totals for customer invoices.

To temporarily stop the linked credential and hostname paths, send `PATCH /v1/account/platform-tenants/{id}` with `{"status":"suspended"}`. New keys cannot be issued for its linked consumers while suspended. Linked hostnames are blocked when tenant-surface routing is enabled. Send `{"status":"active"}` to resume. Existing keys are not revoked or rotated by either transition.

There is no tenant delete. A tenant you no longer serve ends in the offboarded (suspended) state: use the offboarding plan above, which revokes its credentials and detaches managed resources while keeping its usage, finalized statements and receipts for billing and audit ([ADR-364](adr/364-platform-tenant-offboarding-plan.md)). A `DELETE` on a tenant is not a supported route.

On requests authenticated with a linked consumer key, or anonymous requests routed through a verified tenant-surface hostname, Gregale sends `X-Faas-Platform-Tenant-Id` to the guest and records `platform_tenant.id` on its request/forward traces. This is the stable account-level customer ID across apps and key rotations. It is distinct from `X-Faas-Tenant-Id`, which remains the app owner's account ID. Anonymous traffic on other domains receives no claim; incoming copies of the header are stripped. A consumer key presented on a hostname bound to a different platform tenant, including an unlinked key, is rejected with the same non-enumerating invalid-key response. Suspension is checked on cached hostname routes as well as cache misses; a custom-domain request may fail closed if the tenant guard's database read is unavailable.

When API monetization is on, the same requests carry `X-Faas-Platform-Tenant-Features`, the customer's [plan features](api-monetization.md#plan-features). The SDKs' `tenantHasFeature` reads it.

## Require customer identity on an app

Enable the app ingress policy when creating or deploying the app, so it is active from the first request:

```sh
gregale deploy --path . --app --name my-api --platform-tenant-required --no-require-authn
```

The equivalent create API request is `POST /v1/apps` with `{"slug":"my-api","platform_tenant_required":true,"require_authn":false}`. On Pro and Scale, the CLI also opens the separate public-auth gate when `--no-require-authn` is specified. The tenant policy continues to reject traffic without verified customer identity. For an existing app, enable it after linking your customer identities:

```sh
gregale app my-api --platform-tenant-required
```

The equivalent API request is `PATCH /v1/apps/my-api` with `{"platform_tenant_required":true}`. The setting is available on Hobby and above and appears in the app response. A request reaches the app only when Gregale verified a platform tenant through a linked consumer key, a verified tenant-surface hostname, or an opted-in JWT authorization rule with a tenant claim. Keep `consumer_auth_mode` at `optional` when accepting hostname or JWT identity without a consumer key. Anonymous requests on the ordinary app domain, unlinked consumer keys, and caller-supplied `X-Faas-Platform-Tenant-Id` headers receive `403 platform_tenant_required`. The check runs before fixed edge responses, cache lookup, and workload wake. Edge-handled CORS preflight, redirects, and health/crawler answers remain edge responses; authenticated deployment smoke remains available for rollout checks. Use `gregale app my-api --no-platform-tenant-required` to allow app traffic without tenant identity again.

The CLI provides the same lifecycle with `gregale platform-tenants add|apply|list|info|activation|link-consumer|link-surface|usage|suspend|resume`.

### Repository and project deploys

Source-reference deploys accept the same policy and authentication flags:

```sh
gregale deploy --repo owner/repo --ref main --name my-api --platform-tenant-required --no-require-authn
```

For a project, declare the policy on each customer-facing Compose workload so it also applies to later GitHub push reconciliations and newly added workloads:

```yaml
services:
  my-api:
    build: ./api
    x-gregale-platform-tenant-required: true
  worker:
    build: ./worker
```

Use `false` to explicitly disable the policy. Omission preserves an existing app's setting and defaults to disabled for a new app. Managed image services cannot declare this app policy.

```sh
gregale deploy --path . --project --project-slug my-platform --dry-run --platform-tenant-required
gregale deploy --path . --project --project-slug my-platform --platform-tenant-required
```

The project flag overrides the Compose declaration for the workloads selected by `--only` and `--exclude` in that deploy. It persists on those apps, but does not establish a default for workloads added on a later push; use the Compose declaration for that. Scan shows the requested policy and binds the override into its plan token. API clients must repeat the same optional `platform_tenant_required` multipart field on scan and apply. A changed or omitted override requires a new scan.

The tenant policy adds a gate to existing authentication settings. Project deploys retain the plan's operator-authentication defaults; configure the separate app gate with `gregale app my-api --no-require-authn` when customers should authenticate using their linked keys, hostnames, or JWTs. The project deploy command does not accept `--no-require-authn`.

Suspension does not block anonymous traffic on unlinked app domains, independent JWT authentication on those domains, or credentials not linked to the tenant. Configure those separately if you need a complete customer access ban. Account-scoped platform-tenant management requires the same MFA-gated account scopes as API consumer management; tenant-self read tokens are separate and remain limited to the tenant's own usage and finalized statements. Free plans do not expose the feature.


## Tenant-aware background requests

An existing `kind=async` edge rule can queue a customer-platform HTTP route
(such as `POST /documents`) and return `202` before waking the app. The guest
uses the same verified `x-faas-platform-tenant-id` and PostgreSQL tenant
transaction as a synchronous request. No tenant ID belongs in the payload.
An `Idempotency-Key` is scoped to app and verified tenant, so two customers may
use the same key without sharing a job.

The acceptance returns an invocation ID and a relative control API
`status_url`. Use that URL on the Gregale control API origin with a separate
tenant-bound access token. The `ck_...` app credential is used for enqueue;
it does not authorize the control API. The owner issues these capabilities
through the existing tenant access-token endpoint:

| Capability | Endpoint |
|---|---|
| `platform_tenant:invocations:read` | `GET /v1/platform-tenant-self/invocations/{id}` |
| `platform_tenant:invocations:manage` | `POST /v1/platform-tenant-self/invocations/{id}/cancel` |
| `platform_tenant:invocations:manage` | `POST /v1/platform-tenant-self/invocations/{id}/replay` |

A read response includes state, attempts, result and failure information. It
omits the original payload, headers and owner metadata and is never cacheable.
Missing, foreign and unbound invocations return the same 404. Replay accepts
only failed or dead-lettered work, creates a fresh invocation with the original
tenant and request, and supports an `Idempotency-Key` scoped to that original
invocation. Automatic retries keep the same identity.

Suspended customers may read and cancel existing work, but cannot enqueue or replay new work. Suspension holds new claims without using attempts or async quota. Resume makes
pending work eligible on the next scheduler tick. Maximum-age deadlines still
apply while suspended. Work already claimed may finish; cancellation of a
running request cannot undo side effects. Applications should make repeated
worker execution safe: a durable queue can redeliver after a lost response.

This support covers deferred HTTP requests. Tenant-bound named queue batches,
OCI Jobs and AppTasks are not supported by this delivery contract. The
`test-customer-platform` gate exercises two real customers, queued requests,
results, retry, replay, cancellation and suspension against PostgreSQL and the
Node starter with a warm guest substitute. Native KVM delivery acceptance is
still outstanding. See [ADR-376](adr/376-platform-tenant-async-invocations.md).

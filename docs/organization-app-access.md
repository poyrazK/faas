# Team access to applications

Applications created through `POST /v1/orgs/{slug}/apps` retain their
organization. Members use the existing application URLs and SDK methods;
the application identifies its organization. An `X-Active-Org` header or `org`
query parameter cannot change that ownership.

| Operation | Owner | Admin | Developer | Viewer | Billing |
|---|---|---|---|---|---|
| App/configuration metadata and deployment/build reads | yes | yes | yes | yes | no |
| Live and archived logs | yes | yes | yes | yes | no |
| Configuration, deployments, park/wake | yes | yes | yes | no | no |
| Secret writes/rotation | yes | yes | yes | no | no |
| Security policy and trusted publishers | yes | yes | no | no | no |
| Delete/restore an app | yes | yes | no | no | no |
| Alert rules, log drains, webhooks and outbound bindings: read | yes | yes | yes | yes | no |
| Alert rules, log drains and webhooks: create, change, delete; unbind an outbound integration | yes | yes | no | no | no |
| App credentials (consumer keys, inbound-webhook secrets, issue ingest tokens, realtime endpoint auth and publisher/worker credentials, AI access tokens): list, rotate, revoke | yes | yes | no | no | no |

Secret reads return metadata, never values. Billing members can use the safe
organization app inventory and existing billing surfaces.

A company app's alert rules, log drains and webhooks send company data out of
Gregale, so owners and admins govern them, whoever created the app; each one
records the member who created it. The app creator's own account-wide alert
rules and notification channels stay the creator's: other members neither
see them through the app nor bind them to its rules. Binding an outbound
integration stays with the app's creator, whose provider credential it uses.
See ADR-20261026151103.

A company app's credentials keep working after the member who minted them
leaves, so owners and admins list, rotate and revoke them whoever created the
app: API consumer keys, inbound-webhook signing secrets, issue ingest tokens,
the realtime endpoint's client authentication and its publisher and worker
credentials, and AI gateway access tokens (issuing an AI access token stays
with the creator, whose provider credential it spends). See
ADR-20261026151103 amendment 1.

Use an organization-bound API key when working on a teammate's app. Its scope
must also permit the operation: a read key cannot deploy, even for an admin.
Interactive sessions use the user's current membership. The app's original
creator also obeys their current role. Removed members using a personal session
receive 404 on subsequent resource requests; their revoked organization keys
receive 401. Insufficient roles receive 403. A legacy unbound account key
attempting to access a teammate's app receives 409 `org_api_key_requires_org`.

The first shared surface covers app detail/configuration, env and secret
management, security/publishers, image or multipart deployment creation,
deployment list/latest/summary/cancellation/retry, deployment/build evidence,
and live/archive logs, and edge rules: members who can read the app read its
rules, history, events, stats and traces, and owners and admins create,
change and delete them, roll them back and switch attack mode (purging cached
responses takes the deploy permission). Edge-rule lists and CORS presets stay
with the account that holds the app's rules; the app's dashboard page manages
the lists its rules use. The exact reviewed routes are in
[`routes.go`](../pkg/apid/appaccess/routes.go). Additional operations require a
permission review before teammates can use them. Account-wide inventories remain
creator-scoped and filter apps the caller can no longer read; select the
organization's app inventory for team discovery.

Application admission uses the organization's existing plan and one shared
budget across all creators. Production, developer and PR-preview apps have
separate pools. Deleted apps release slots; restoring an app must fit the same
pool as creation. Company apps do not consume their creator's personal app slots.
An organization plan downgrade blocks further admission when the pool is full;
it does not delete existing applications.

Other per-account plan allowances follow the app's billing subject
(ADR-202610171904): API consumer keys, log drains, realtime endpoints, inbound
and outbound webhooks, alert rules, CORS presets, triggers, pending custom domain
claims, captured and imported OpenAPI
documents, crons (created
singly, by a deploy or by a project apply) and reserved
(`eviction_priority: reserved`) apps. Once an
organization has adopted billing, a company app's resources count toward the
organization's allowance, whoever created the app, and never toward the
creator's personal one. Until then a company keeps its existing policy: its
creator's company resources share the creator's allowance, with the
creator's personal apps and account-wide resources. Public consumer sign-up
on a company app issues keys under the plan the app runs on.

Core app resources keep stable storage UUIDs and sealed bytes. After organization
billing adoption, the organization supplies runtime entitlements, abuse controls,
request budgets and future usage billing. Human verification, audit attribution
and credential revocation continue to use the actual caller. Organizations do
not become login accounts.

Free organizations own resources immediately, so each has its own Free app and
allowance. An account may own one organization on the Free plan
(`api.FreeOrganizationsOwnedMax`); creating another answers `403
org_free_limit_exceeded` until one is upgraded or deleted
(ADR-20261031090658). Ownership transfers also check the new owner's Free
capacity atomically with creation and other transfers. A refused transfer keeps
both roles unchanged; making room permits a retry. Paid organizations consume
no Free ownership slot. Existing paid organizations adopt
ownership when their own provider-qualified subscription is confirmed; a customer
ID or cached subscription handle alone does not activate it. Until then, existing
billing remains in place and creator erasure returns 409. Personal provider IDs
and historical usage are not reassigned. Adoption remains permanent after a
subscription ends.

After adoption, removing and erasing a creator preserves core company apps,
deployments, builds, configuration, sealed secrets and runtime identities.
Personal resources are erased. Adopted company projects and their core
environment/release records also survive (ADR-202610171905 below). Data services, GitHub
installation bindings and other unconverted references still block erasure atomically. A sole
company owner must transfer ownership or delete the company organization, even
when there are no other members.
Personal exports exclude company application resources after departure.
See [ADR-202610171904](adr/202610171904-organization-resource-lifecycle.md) for the exact boundary.

Organization financial APIs are scoped by URL:

- `GET /v1/orgs/{slug}/billing/status` and `GET /v1/orgs/{slug}/usage` require organization view permission.
- `GET /v1/orgs/{slug}/invoices` requires billing permission.
- `GET /v1/orgs/{slug}/billing/portal` and `PATCH /v1/orgs/{slug}/plan` require the owner, admin credential scope and the existing verification/step-up posture.
- `PUT /v1/orgs/{slug}/billing/email` uses the same owner permissions and moves the provider customer before saving the email. Overlapping changes keep the provider and saved email in the same order; a provider refusal preserves the saved email.
- `GET /v1/orgs/{slug}/overage-cap` requires organization view permission; `POST /v1/orgs/{slug}/overage-cap` sets or clears the organization's monthly spend cap and requires the owner like a plan change. The organization's apps stop at its cap, not at a member's (ADR-20261030093512).

The Go client exposes `GetOrgBillingStatus`, `GetOrgUsage`, `ListOrgInvoices`,
`GetOrgBillingPortal`, `ChangeOrgPlan`, `GetOrgOverageCap` and `SetOrgOverageCap`. The OpenAPI contract and generated Node
and Python clients include these operations. Paid plan changes remain pending
until the provider confirms them.

## Billing status

An organization follows the account dunning ladder (spec §4.7). While it is
past due its apps keep serving and members keep their roles: they read,
configure, rotate secrets, and revoke or remove credentials and integrations
as usual, across apps, projects and managed PostgreSQL. As for a past-due
personal account, deploys are refused with 402 `billing_past_due` and dev
bridges do not relay. Once
suspended, its apps park and the organization's resources answer 402 until
billing is resolved.

## Organization projects and environments

Use `/v1/orgs/{organization}/projects` for company projects. Ownership comes from
`projects.org_id`; a creator's storage UUID, active-org header or query parameter
cannot select another company. Project summaries expose `org_id`. Existing IDs,
sealed configuration and storage paths remain stable after creator erasure.

| Project operation | Owner | Admin | Developer | Viewer | Billing |
|---|---|---|---|---|---|
| Project, environment, configuration and release reads | yes | yes | yes | yes | no |
| Source upload, deployment, promotion and rollback | yes | yes | yes | no | no |
| Empty environment creation and non-secret configuration | yes | yes | yes | no | no |
| Source settings, environment protection and security policies | yes | yes | no | no | no |
| Approving a protected environment plan | yes | yes | no | no | no |
| Project/environment deletion | yes | yes | no | no | no |

API-key scopes and human MFA/verification still apply. App-scoped deploy tokens
cannot administer an entire project. A deploy token acts as the member who
minted or last rotated it, with that member's current role, so it stops working
when they leave; tokens minted before 2026-11-10 act as the app's creator
(ADR-20261110190500). Only a key's holder can rotate an organization key,
because rotation returns the new key's plaintext; owners and admins can still
revoke anyone's. An organization key cannot manage its holder's personal
account, keys or sessions (`/v1/keys`, `/v1/auth/sessions`, account deletion,
restore, export, email, MFA, sign-in methods, billing and plan); it can still
read `GET /v1/account`. A company key cannot access personal
projects or another company's project, even when its human belongs to both.
From your personal workspace, only the key the CLI saves when you sign in
(`gregale login` or `gregale signup`) acts as you in a company organization; other personal keys (the MCP sign-in key, keys you
minted for CI or an agent) cannot reach the company's projects, apps or
`/v1/orgs/{slug}/…` routes, and protected environments treat them as keys, not
as you. Mint a key in the organization for automation.
The API rechecks current membership before replaying responses; promotion and
rollback operation keys are partitioned by actor and credential.

For a new company project, upload the existing multipart body (`source`,
`project_slug`, and deployment options) to `POST /v1/orgs/{organization}/projects`;
preview it at `POST /v1/orgs/{organization}/projects/scan`. An adopted company's
new project uses the company's resource namespace. Existing paid organizations
awaiting billing adoption retain the compatibility namespace and erasure guard.

For an existing project, use `POST /v1/orgs/{organization}/projects/{slug}/scan`
and `/deploy`. These URLs also work for migrated projects that retain the old
creator UUID as their storage namespace. The uploaded `project_slug` must match
the path. Personal collection uploads remain personal and cannot deploy a company
project through `/v1/projects`.
After billing adoption, deployment-rate admission shares the company's budget
across these resource namespaces. Existing personal deployment windows stay with
the individual account.

Every reviewed project/environment path is also served below
`/v1/orgs/{organization}/projects/{slug}`: environment inventories and creation,
configuration/diffs, shared secrets, release sets (publish, activate,
deactivate, rollback, staging and verification runs), feature flags, release
secrets, deployment readiness, qualifications, promotion previews, approvals,
promotions, rollbacks, source settings and deletion. Use these paths for a
company project: `/v1/projects/{slug}` resolves the slug in your own
namespace, which never holds an adopted company's projects. A key limited to
projects reaches its company projects through these paths and the
organization project list. The exact permission list is
[`projectaccess/routes.go`](../pkg/apid/projectaccess/routes.go). Legacy project
URLs and dashboard lists also enforce departure and role changes.

A company project links its repository through the company's own GitHub
installation, never a member's personal one
([ADR-20261110200000](adr/20261110200000-organization-owned-github-installations.md)).
An owner or admin connects it from the GitHub section of the organization's
dashboard page (Connect GitHub for the company); the role is checked again
when GitHub returns. The same section lists the company's installations to
every member and lets owners and admins disconnect one, which unlinks every
company project bound through it. An installation belongs to one Gregale owner, so disconnect it from a
personal account before connecting it for the company. Owners and admins then
set `repo_full_name` with `PATCH /v1/orgs/{organization}/projects/{slug}`;
members list the company's installations at
`GET /v1/orgs/{organization}/github/installations`. A member leaving does not
disconnect it.

Company projects also reach GitOps, environment copies, full clones and the
browser review of a protected promotion
([ADR-20261112230000](adr/20261112230000-company-project-gitops-clones-browser-approvals.md)).
Every member reads GitOps status and plans. Binding, changing, rebinding or
detaching an environment's Git source, and adopting it, need owner or admin, as
linking the repository does; the source is the project's GitHub repository,
and GitLab sources are refused (`gitlab_company_project_unavailable`) because a
GitLab connection belongs to one member. Developers approve revisions and set
GitOps overrides; in a protected environment other than production both need
owner or admin. Developers copy an environment (`from_environment`) or start a
full clone; copying a protected environment other than production needs owner
or admin, as branching it does. An agent's request for a browser review of a
protected promotion is approved by an owner or admin in the browser and
exchanged only by the member whose credential asked for it; the approval
records the approving member, so release approval policies judge them.

A company manifest may declare `async_routes`, which write async edge rules on
the project's apps; deploying one (including `async_routes: []`, which clears
them) needs owner or admin, as writing edge rules directly does, and a
developer gets 403
([ADR-20261114090000](adr/20261114090000-company-project-manifest-async-routes.md)).
Managed PostgreSQL bindings use the company
ownership rules below. Other data services and GitHub/GitOps references still
prevent creator erasure.

Go clients provide organization project methods such as `GetOrgProject`,
`CreateOrgProjectEnvironment`, `DeployOrgProject`, `PromoteOrgProjectEnvironment`
and `RollbackOrgProjectEnvironmentPromotion`. Generated Node/Python project
clients include the organization routes. Personal clients retain their URLs.
`Client.WithProjectOrganization("acme")` sends every project call of an existing
client to the company's routes. In the CLI, put `--org` before the command:
`gregale --org acme deploy --project`, `gregale --org acme projects list`. The
reviewed-plan (`apply-plan`), safe-release (`safe-deploy`) and connected-repository
(`scan/source-ref`) entry points have company forms under
`/v1/orgs/{organization}/projects/` and need the deploy role
([ADR-20261113090000](adr/20261113090000-company-project-safe-deploys.md)).
A company scan or deploy that names a repository resolves it through the
organization's own GitHub installation only; an organization that does not yet
own its resources answers 409 until billing adoption, and a member's personal
installation answers 404. A plan reviewed for a personal project, or for
another organization, is refused when applied as a company deploy.
See [ADR-202610171905](adr/202610171905-organization-project-ownership.md) for migration and
acceptance requirements.

## Managed PostgreSQL

Use `/v1/orgs/{organization}/postgres` for company databases. The reviewed paths
cover database inventory, capabilities, creation, reads, deletion, restore,
resize/compute policy and operation status; database bindings support app and
environment scopes, reads, deletion and rotation. Aggregate usage is available
at `GET /v1/orgs/{organization}/postgres/usage`.

| Operation | Owner | Admin | Developer | Viewer | Billing |
|---|---|---|---|---|---|
| Database and binding metadata | yes | yes | yes | yes | no |
| Create, restore, configure or delete databases | yes | yes | no | no | no |
| Attach/detach app and environment bindings | yes | yes | yes | no | no |
| Rotate database binding credentials | yes | yes | no | no | no |
| Aggregate PostgreSQL usage | yes | yes | yes | yes | yes |

The app and database must have the same persisted organization owner. A
company database can bind to an older company app whose storage namespace still
contains the creator UUID. The API returns metadata; it delivers credentials
through the existing sealed app-secret pipeline. Existing database, binding,
provider and credential identities survive removal and erasure of the creator.
Shared project manifests resolve database names/IDs only within that company.
API keys that attach these bindings through a source manifest need
`postgres:manage` or `admin` in addition to deployment permission.
Delete live managed databases before deleting their organization.

New organization database collections require completed billing adoption.
The organization's plan, database quota and usage totals then apply across all
its storage namespaces. Company cost summaries include retained database usage
history; the underlying ledger subjects and invoices keep their identities.
Personal API collections, dashboard overviews, usage
and exports exclude adopted company databases. Historical audit references to
company databases and bindings are also excluded from personal exports.

Current membership and credential scope are checked before idempotency replay.
Database intent transactions serialize against offboarding, including writes
through the independent PostgreSQL catalogue. Existing cutover and full clone
operations remain outside the shared HTTP permission list.

Go clients expose methods including `ListOrgManagedPostgresDatabases`,
`CreateOrgManagedPostgresBinding`, `RestoreOrgManagedPostgresDatabase` and
`GetOrgManagedPostgresUsage`. Generated Node/Python clients expose the same
organization routes. See [ADR-202610171906](adr/202610171906-organization-managed-postgres-ownership.md)
for backfill, rollout and acceptance requirements.

## Ownership and organization security

Only an owner can invite an admin. Transferring ownership and deleting the
organization need a signed-in browser session; an API key gets
`browser_session_required`, and deletion also asks you to confirm your
sign-in. The new owner must be an active member whose account is not
suspended or pending deletion. Creating or rotating an organization API key
emails the owners; deleting the organization emails owners and admins.

### Require two-factor authentication

An owner can require every member to use two-factor authentication:

```
PUT /v1/orgs/{slug}/security-policy  {"require_mfa": true}
```

You need two-factor authentication yourself to turn it on. While it is on,
a member without it is refused on the organization's routes with
`org_mfa_required`, from the dashboard and with API keys alike, until they
enrol. Their personal apps and keys are not affected. Owners and admins are
emailed whenever the policy changes. See ADR-20261114170352.

If an organization's owner can no longer act (suspended or leaving), support
can make another active member the owner; see
[the runbook](runbooks/org-owner-recovery.md).

## Removing a member

Removing a member, changing a member's role, transferring ownership and
inviting an admin email every owner and the member concerned; changing the
billing email emails the previous billing address and the owners
(ADR-20261111130000). An invitation only works while the member who sent it
is still an owner or admin: invitations an admin sent stop working when the
admin is demoted or removed.

`DELETE /v1/orgs/{slug}/members/{user_id}` removes the member and revokes their
organization API keys (including rotation grace keys), deploy tokens for the
organization's apps (those on apps they created and those they minted on
teammates' apps), and outstanding invitations to their email in the org, in
one transaction. Personal sessions/credentials and other organizations' keys
remain valid. Company applications and already accepted workloads keep running.

The same transaction stops what the member set up on the company's apps
(ADR-20261026151103): their webhook alert rules, log drains and app webhooks
are paused; their alert rules that roll back, demote or promote keep doing so
without their webhook; and their notification channels are unbound from the
company apps' rules. An integration that predates authorship counts as the app
creator's. Drains an application standard manages are left alone. The removal's
activity entry says how many were paused, and an owner or admin re-points and
re-enables them. Their account-scope release webhooks stop receiving the
company's deployment, rollout and GitOps events. Company apps they created stop
billing customers through their account: their billing runs skip those
customers, sign-up closes and the customer portal is unavailable (see
[API monetization](api-monetization.md#company-apps)).

An in-flight shared-app or organization mutation must still hold its original
membership revision when its database transaction begins. A change that already
holds that lock finishes before removal; if removal commits first, the stale
mutation returns 403. Earlier commits in a multi-transaction request remain valid.

Active live/archive logs and app debugger/task connections recheck access once
per second. Removal, role changes, credential revocation/expiry, or a failed
authorization lookup cancel the connection and its upstream work. Closure is
eventual through these checks; database writes use transaction locks rather than
the polling interval. Reinstating a member does not revive a previous revision
or revoked org key.

The filtered app, deployment, build, domain, cron, instance, secret, invocation
and app-metrics inventories hide company resources after departure. Pagination
keeps older personal resources reachable and does not expose hidden company
resource IDs or secret names in its cursors. Domain, cron, edge-rule,
invocation, delayed-task, workflow-run, release-freeze, managed operation,
commit-source, preview-status and deleted-app ID URLs also enforce current
membership, while their legacy operations still require the creator to be
owner/admin. So do routes that name a company app in the request body or query
string, such as creating a cron, custom domain, release freeze, CORS preset,
dev bridge or managed PostgreSQL cutover. An open dev bridge keeps enforcing
it: the relay rechecks its creator's organization access on every request and
on open connections, so leaving the company ends the bridge at once. Trigger
URLs enforce membership too;
legacy `/v1/triggers` administration covers personal apps only, as described
in [organization queues](organization-queues.md).

Account-owned jobs, object storage, queues, GitHub/GitOps bindings and unreviewed
project integrations still need separate organization coverage. Offboarding
here covers the reviewed company control plane; it does not change end-user
authentication inside a deployed application.

See [ADR-202610171901](adr/202610171901-organization-application-authorization.md) for the
migration boundary, and [ADR-202610171902](adr/202610171902-organization-offboarding-fences.md)
for offboarding and its acceptance contract.

## Object storage

Company buckets stay attached to their existing app and environment. Every
storage route under `/v1/apps/{slug}/` that has a reviewed company permission
is also served under `/v1/orgs/{organization}/apps/{slug}/`: buckets, objects
and versions, tags and protection, versioning, lifecycle, CORS, encryption,
object lock, notifications and compute triggers, multipart uploads, signed
URLs, write receipts, capacity reconciliations, S3 keys and their copy
sources, API-key grants, compute bindings and upload routes. The existing app
URLs enforce the same company permissions. Aggregate
usage is at `GET /v1/orgs/{organization}/object-storage-usage`.

| Storage operation | Owner | Admin | Developer | Viewer | Billing |
|---|---|---|---|---|---|
| Bucket, object listing and binding metadata | yes | yes | yes | yes | no |
| Create/delete buckets, change bucket settings, objects and multipart uploads, sign URLs, manage upload routes, user S3 keys and API-key grants | yes | yes | no | no | no |
| Attach/detach application bindings | yes | yes | yes | no | no |
| Rotate application binding credentials | yes | yes | no | no | no |
| Aggregate storage usage | yes | yes | yes | yes | yes |

Credential scopes and MFA still apply. A storage read key needs a bucket read
grant to list objects. Grants target current members' keys in the same company;
company keys cannot reach personal storage. Company storage mutations require
billing adoption. Source-manifest creation and environment cloning remain
closed.
Existing app credentials and upload routes keep their durable application authority.

Removing a member or changing their role revokes their human S3 keys. A request
that authenticated earlier must pass the membership fence before committing a
storage intent. Rejoining does not revive revoked keys. Application bindings
continue working after the creator leaves or is erased: bucket and provider IDs,
object paths, versions, sealed secrets and binding IDs stay the same. A remaining
owner/admin can rotate the binding. Company storage is excluded from personal
cleanup and exports. Delete company buckets before deleting the organization.

After billing adoption, capacity, request, egress and authorization budgets
aggregate the company's buckets across their original storage namespaces. Current
usage heads are invalidated at adoption and must be replaced with freshly allocated
provider evidence. Reports observed before that cutover cannot restore those heads.
Historical reports, finalized invoices and delivery receipts retain their original
financial subject. A finalized current-month charge must be reconciled before
adoption. Provider exports allocate older months to the original namespace and
the cutover month onward to the company.

Go clients expose methods including `ListOrgObjectBuckets`,
`CreateOrgObjectStorageComputeBinding`, `CreateOrgObjectS3Credential`,
`RotateOrgObjectStorageComputeBinding` and `GetOrgObjectStorageUsage`. Generated
Node and Python storage clients cover the same reviewed routes. See
[ADR-202610171907](adr/202610171907-organization-object-storage-ownership.md) for the migration
and rollout requirements.

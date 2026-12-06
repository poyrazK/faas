# ADR-20261019071733 · Deploy freezes and release windows

- **Status:** accepted (shipped in PR 5034, 2026-10-20); n2 metal drill passed 2026-10-26 (`cmd/e2e/release_guards_drill_metal_test.go`); amendment 1 (2026-10-26); amendments 2-3 (2026-10-28); amendment 4 (2026-10-29)
- **Date:** 2026-10-19
- **Follows:** [ADR-1446](1446-safe-releases-by-default.md) (production releases), [ADR-1445](1445-post-release-watch.md) and [ADR-625](625-first-wake-5xx-rollback-from-request-telemetry.md) (automatic rollbacks)
- **Decision:** An account can freeze production releases for all of its apps or for one app: for a fixed window, every week at set hours, or for a while after Gregale rolls a release back automatically. While a freeze is active, every path that creates a production deployment refuses with `409 release_frozen`, naming the freeze. A person can override one release with a reason, which is audited. Rollbacks are never frozen.
- **Why:** Teams stop releasing over holidays, on Friday evenings and while an incident is open. Today that is a convention each person has to remember. Nothing stops a CI job or a GitHub push from releasing into the window, and nothing records who released anyway.
- **Rejected alternatives:**
  - **Freezing in the CLI only.** GitHub deploys, CI calls through the API, project promotions and the SDKs would all bypass it. apid creates every deployment, so apid enforces the freeze.
  - **Holding rollouts already in progress.** A freeze that pauses a half-rolled-out canary leaves two revisions serving for the length of the freeze. In-progress rollouts finish. A freeze only stops new releases from starting.
  - **Freezing config changes.** Rotating a leaked secret during an incident must not need an override, and the config guard ([ADR-1451](1451-guarded-reversible-config-changes.md)) already reverses a bad config change. Config writes are not frozen.
  - **Freezing after every automatic rollback by default.** The next release after a rollback is usually the fix, so a default freeze would block it. The freeze after a rollback is a policy the team opts into.

## Decision

### Freezes

A freeze row (`release_freezes`) belongs to an account and covers either one app or, with no app, all of the account's apps. It has one of three kinds:

| Kind | Active when | Fields |
|---|---|---|
| `window` | `starts_at <= now` and (`ends_at` is null or `now < ends_at`) | `starts_at`, optional `ends_at` (null: until lifted) |
| `weekly` | `now`, in `time_zone`, falls inside a weekly occurrence: a set of weekdays, a start minute and a duration. An occurrence may run past midnight or into the next week. | `weekly_days` (bitmask, bit 0 = Sunday), `weekly_start_minute`, `weekly_duration_minutes`, `time_zone` (IANA) |
| `after_rollback` | never by itself. When Gregale rolls a covered app back automatically, apid creates a `window` freeze for that app, starting now and lasting `after_rollback_minutes`, with source `automatic_rollback`. | `after_rollback_minutes` |

Every freeze carries a `reason` (1–200 characters) and its creator. Lifting a freeze stamps `lifted_at` and `lifted_by`; the row is kept for the audit trail. An account may hold at most `api.ReleaseFreezesMax` unlifted freezes.

### What a freeze blocks

A freeze blocks creating a **production deployment**: deployment scope `default`, which is where a project's `production` environment deploys. It covers every creation path:
- the deployment API (image and JSON);
- multipart source deploys;
- upload sessions;
- git-ref deploys;
- GitHub push deploys;
- project image deploys;
- promotions into production.

It does not block:
- rollbacks, manual or automatic;
- rollouts already in progress;
- preview and other non-production scopes;
- config and secret writes.

A blocked request gets `409 release_frozen`. The problem lists the active freezes (`id`, `kind`, `reason`, `ends_at` for windows, creator) and the hint to override. A GitHub push deploy that hits a freeze is not created. The bridge reports the freeze as the failure reason for that commit.

### Override

A deploy request may carry `override_freeze` with a reason (1–200 characters). In the CLI this is `--override-freeze REASON`, and multipart deploys take the `override_freeze` form field. apid then creates the deployment and emits the audit event `release.freeze_overridden`, recording the freezes it overrode, the reason and the principal. Any principal allowed to deploy may override. The point of the override is that it is recorded, not that it is hard to do.

### Surfaces

- API:
  - `GET /v1/freezes[?app=SLUG]` lists unlifted freezes that are active, upcoming or policies.
  - `POST /v1/freezes` creates a freeze.
  - `DELETE /v1/freezes/{id}` lifts one.
  - `GET /v1/apps/{slug}/freeze-status` answers whether a production release would be refused now, and when the next window starts.
- CLI: `gregale freeze create|list|lift|status`, and `--override-freeze` on `gregale deploy`.
- Audit events: `release.freeze_created`, `release.freeze_lifted` and `release.freeze_overridden`. Automatic freezes are created with source `automatic_rollback` and the rolled-back deployment in their reason.

## Consequences

- A release refused by a freeze costs nothing: no build runs, no upload is kept and no deployment row exists.
- Weekly windows are evaluated in the freeze's time zone, so they follow daylight-saving changes.
- Freezes are per account. Org-wide freezes across several accounts are out of scope. (Superseded by amendment 4: a company organization owns its apps' freezes.)
- Project-level freezes, and freezes on non-production environments, are follow-ups. An app-level freeze on each app of a project covers the case meanwhile.

## Amendment 1 (2026-10-26): every path that releases into production

A release-tooling audit found paths that created or activated production releases without asking the freeze:
- deployment retries (`POST /v1/deployments/{id}/retry` and the dashboard retry form);
- GitOps graph activation in an environment;
- runtime upgrades.

All three now meet the freeze.

- **Production scopes.** A production release is one in the `default` scope or in a project's `production` environment, whose deploys and promotions use the scope `production` (`freeze.IsProductionScope`). The "What a freeze blocks" section said the production environment deploys to `default`; it deploys to `production`, and both are covered.
- **Retries.** A retry creates a new release from the failed one's inputs. A freeze refuses it with `409 release_frozen`. A retry carries no override: the refusal says to lift the freeze or deploy again with `--override-freeze REASON`, which records the override as before.
- **GitOps activation.** A graph prepared for the `production` environment is not activated while a freeze covers one of its member apps. Like the break-glass pause, the sync stays unconverged and activates on a later reconciliation once the freeze ends. An approved revision is not an override.
- **Runtime upgrades.** Staging an upgrade refuses an app a freeze covers (`runtimeupgrade.ErrReleaseFrozen`). It fails closed when freezes cannot be read, since a platform upgrade can wait. Upgrades have no customer route yet. Before customer admission ships, the cutover must also hold while a freeze is active, because a freeze can start between staging and cutover.
- **Metrics.** `faas_release_guard_decisions_total{guard="freeze",outcome="refused|overridden"}` counts refusals and overrides on every path (`pkg/releasemetrics`). The runbook is `docs/runbooks/FaasReleaseGuards.md`.
- **Dashboard.** `/dashboard/apps/{slug}/release-safety` shows the active and next freezes, alongside the app's gates, approvals and scheduled releases.

## Amendment 2 (2026-10-28): runtime upgrade cutover holds while frozen

Amendment 1 left one gap: a freeze that starts after staging, while the
upgrade's candidate builds, did not stop the cutover. Now the runtime upgrade
executor reads the app's freezes before every advance
(`runtimeupgrade.ReleaseFreezeHold`). While one is active, a ready upgrade
keeps waiting (phase `waiting`, no blocker) instead of switching traffic, and it
completes once the freeze lifts or ends. A freeze read that fails holds the
upgrade too: the iteration fails and its lease expires. The upgrade's deadline
still applies, so a long freeze ends it as `deadline_exceeded`. The claim
carries the account, app and serving deployment from the row it already
returns, so no query or schema changes.

## Amendment 3 (2026-10-28): releases parked before a freeze, and the override audit

- **A parked release waits for the freeze.** A freeze refuses creating
  production releases, but a release deployed without traffic before it began
  could ship during it through `traffic`, promote or a rollback to it, with no
  override and no audit. Giving traffic to a live release that is at 0% by
  choice, has never completed a rollout and was created before the active
  freeze's current start is refused with `409 release_frozen`. A release
  deployed during the freeze passed the freeze check, or its audited override,
  when it was created. A release that completed a rollout served before; going
  back to it is a rollback, which freezes never refuse.
- **The override is audited once the release exists.** A deploy emitted
  `release.freeze_overridden` at the freeze check, so a deploy that then failed
  validation left an override for a release that never existed. The deploy
  paths now emit it after creating the deployment, naming it.

## Amendment 4 (2026-10-29): a company organization owns its apps' freezes

A freeze belonged to an account, but a company app's rows stay under the
account of the member who created it
([ADR-202610171904](202610171904-organization-resource-lifecycle.md)). Only
that member could freeze the app: another admin's `POST /v1/freezes` naming it
got 404. No freeze could cover all of a company's apps. A creator's freeze on
all of their apps also froze the company apps they had created, and their
freezes on company apps went away with their account.

- **Owner.** A freeze belongs to an account or to a company organization
  (`release_freezes.org_id`; exactly one of `account_id` and `org_id`, checked
  by `release_freezes_one_owner_chk`). A company app is covered by its
  organization's freezes, on all of its apps or on that app. A personal app,
  including one in a personal organization, is covered by its account's
  freezes. An account freeze on all apps no longer reaches company apps.
  `freeze.Owner` resolves the owner from the app's persisted `org_id`, and
  every place that checks a freeze reads the app's owner through it: the
  deploy paths, GitHub pushes, GitOps activation, retries, parked releases,
  scheduled releases at scheduling and at start, runtime upgrade staging and
  cutover, and after-rollback policies. An automatic freeze belongs to the
  owner of the policy that created it. Each owner holds at most
  `api.ReleaseFreezesMax` unlifted freezes. A company's freezes are removed
  with the organization, not with any member's account.
- **Routes.**
  - `GET|POST /v1/apps/{slug}/freezes` and `DELETE /v1/apps/{slug}/freezes/{id}`
    list the freezes covering an app and create or lift a freeze on it, for a
    personal or a company app. They take the app's organization access check
    (`pkg/apid/appaccess`).
  - `GET|POST /v1/orgs/{slug}/freezes` and `DELETE /v1/orgs/{slug}/freezes/{id}`
    hold a company's freezes on all of its apps. A personal organization's
    route answers 409: its apps use `/v1/freezes`.
  - `/v1/freezes` holds the account's freezes. Naming a company app there is
    refused with 409 and the routes that hold its freezes, instead of creating
    a freeze that would cover nothing.
  - A freeze in a response carries `org`, the owning organization's slug.
- **Roles on a company.** Every member reads freezes (`org.read_app`). A
  member who deploys (`org.deploy_app`) may create a window, since stopping
  releases is the safe direction, and lift a window they created. Weekly and
  after-rollback freezes are standing policies, so only owners and admins
  (`org.manage_app_security`) create them, as with release gates and the
  approval policy; they also lift any freeze. Overriding a freeze for one
  release is unchanged: anyone who may deploy, with an audited reason.
- **Audit and activity.** `release.freeze_created`, `release.freeze_lifted`
  and `release.freeze_overridden` keep their names and add `org_id` for a
  company's freeze. They also appear in the organization's activity timeline,
  with Gregale as the actor of an automatic freeze.
- **CLI.** `gregale release freeze create|list|lift` take `--org ORG` for a
  company's freezes. `--app` uses the app routes, so it works on company apps.
  `--all-apps` freezes your personal apps.

Freezes existing before this amendment keep their account. On 2026-10-29
production held three freezes, all lifted, so none needed converting.

## Amendment 5 (2026-11-01): overriding a company's freeze needs the right to lift it

Any principal allowed to deploy could override, which amendment 4 kept. For a company organization that let a developer, or any member's CI key, ship past a freeze an owner or admin set for the whole company, with nobody but the audit log told. An override of a company organization's freeze now needs what lifting it needs: an owner or admin, or the member who created the window, with a signed-in session or an admin-scoped key (lifting needs the admin scope since ADR-20261020085706 amendment 5). Others get `403 release_freeze_override_not_allowed`. An account's own freezes keep the open, audited override: one person both sets and overrides them.

## Amendment 6 (2026-11-01): an after-rollback freeze ends when its rollback fails

An after-rollback freeze starts when Gregale requests the automatic rollback. If that rollback does not restore the previous release (ADR-1445 amendment 4), the release it meant to replace still serves and a fix has to ship; the freeze, which only an owner or admin may lift in a company (amendment 5), held it. Gregale now lifts the after-rollback freezes that name the release when its automatic rollback fails, audited as `release.freeze_lifted` by `gregale`.

## Amendment 7 (2026-11-02): a scheduled release overrides a company's freeze on the same terms

Amendment 5 held an immediate release's override of a company freeze to the right to lift it. A scheduled release took its override through a separate check, which only asked for a reason. `release_at` may be up to a minute in the past and the scheduled-release worker checks every 15 seconds, so a member's deploy key could deploy with `release_at` set to now and `override_freeze` set, and ship past an owner's freeze seconds later. Scheduling a release (a deploy with `release_at`, or `PUT /v1/deployments/{id}/schedule`) whose time falls in a company freeze now needs the same right as an immediate override: `403 release_freeze_override_not_allowed` otherwise.

## Amendment 8 (2026-11-03): a scheduled release is built during the freeze it is created in

A scheduled release was checked against freezes only at `release_at`, but it is built, and its release command (a migration) runs, as soon as it is deployed; only its traffic waits. A release scheduled during a freeze for after it so changed the production database during the freeze with no override and no audit (release review 2026-11-03). A deploy with `release_at` is now also checked against the freezes active when it is made, exactly as an immediate release: refused with `409 release_frozen` unless overridden, with the override held to amendment 5 and audited. Rescheduling a release that is already built (`PUT /v1/deployments/{id}/schedule`) is unchanged.

## Amendment 9 (2026-11-03): release graphs and protected environments meet the release guards

Two paths gave a release traffic with none of the guards (release review 2026-11-03):

- **Release graph activation.** `release-sets/activate` and `release-sets/rollback` made a project release graph serve with only binding qualification: a member staged without traffic could ship during the break-glass pause or a freeze, past its app's approval policy, into a protected environment. A member that does not serve yet now meets exactly what `traffic` or promote would give it (the pause, the freezes that began after it was deployed, the app's approvals), and activating a graph in a protected environment other than production is refused. Members already serving, and a deactivation's fallback, are not new releases.
- **Protected environments.** A protected environment takes releases through an approved project plan or environment promotion, but a single-app deploy into one (by `environment`, raw `scope`, or a GitHub push to its scope) needed no approval. Such a deploy is now refused (`409 project_environment_approval_required`) unless it stages the release without traffic, and that staged release cannot take traffic by hand (`traffic`, promote, rollback to it). Production keeps its direct releases, as for its routes (ADR-233): freezes, approval policies and the default rollout hold them.

## Amendment 10 (2026-11-03): publishing a release set meets the same guards

Amendment 9 held `release-sets/activate` and `release-sets/rollback` to the release guards, but `POST .../release-sets` publishes a project release set too, active at once, and it still accepted members staged without traffic with no pause, freeze, approval or protected-environment check (release review 2026-11-03). Publishing a set now holds its members exactly as an activation does.

## Amendment 11 (2026-11-03): configuration of protected environments

A protected environment takes changes through an approved project plan or environment promotion, but env var, secret value and project environment configuration writes into one were not checked, and the runtime reads them on the next wake, so they took effect like a release (release review 2026-11-03). Setting or deleting an env var, setting a secret value, and replacing the project environment configuration in a protected environment other than production are now refused (`409 project_environment_approval_required`). Deleting or rotating a secret stays open for incident response, and production keeps direct config writes, which the config guard (ADR-1451) undoes, as amendment 9 left its releases.

## Amendment 12 (2026-11-05): feature flags of protected environments

Amendment 11 sent a protected environment's variables, secrets and project configuration through an approved plan or promotion, but its feature flags stayed writable directly (release review 2026-11-04). A flag changes what the environment's code does as much as a variable. Changing flags (`PUT /flags`), rolling them back and promoting a flag rollout stage now answer `409` in a protected environment other than production. Reading and inspecting flags stay open. Production keeps direct edits (ADR-233).

## Amendment 13 (2026-11-10): an unreadable freeze refuses the release

A deploy, a retry, first traffic for a release staged dark, a GitHub push and a GitOps activation released when the freezes could not be read: the store error was logged and the release went through (deploy review 2026-11-10). A database error therefore lifted every freeze, including a company admin's freeze and one set after a rollback. A scheduled release, a runtime upgrade and a rollback to a never-served release already waited instead. All of them now refuse: the API answers `503 capacity` with a retry hint, the githubd bridge answers `Unavailable` (githubd retries the delivery), and GitOps activation returns the error so its lease retries. A freeze is part of the release decision, so a release that cannot evaluate it does not happen; the rest of a release needs the same database. An override still needs the freezes it overrides, so `--override-freeze` does not bypass a read failure. Releases outside production scopes never read freezes and are unaffected.

## Amendment 14 (2026-12-05): protected environments hold instead of refusing

With the `protected_environment_approvals` flag on, ADR-20261205155648 replaces amendments 9–12 for protected environments: a developer's (or plain key's) release, release-set change, configuration write or feature-flag change there is held until an owner or admin approves it, and owners and admins act directly, in production too. Approved project plans and promotions stay valid. Freezes, the break-glass pause and app release approvals still apply when a held release starts.

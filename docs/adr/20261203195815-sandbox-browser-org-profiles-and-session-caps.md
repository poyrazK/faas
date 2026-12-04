# ADR-20261203195815 · Sandbox browser: organization profiles and customer-set session caps

- **Status:** proposed (owner decisions, 2026-12-03: org profiles "Org-owned profiles", session cap "Customer-set runtime cap")
- **Date:** 2026-12-03
- **Amends (when accepted):**
  - ADR-20261128180713 §2: a browser profile belongs to a personal account or to an organization that owns its resources.
  - ADR-20261128180713 §3 and ADR-20261117065818 §2: a session's action count is capped by the smaller of the plan's `SandboxBrowserActionsMax` and the session's own `max_actions`.
  - ADR-20261201180101 §3: a `gregale_browser` session may ask for a shorter lifetime than the plan's.
- **Builds on:** ADR-20261130214124 §1 (owner namespaces for organization resources), ADR-20261202083459.

## Context

After ADR-20261202083459, the competitor comparison of 2026-12-01 left four
product gaps. Two are already on main:

- downloads into `/workspace/downloads` (ADR-20261201180101 §2);
- tabs (`SandboxBrowserTabsMax`, Playwright MCP `browser_tabs`).

The other two are open:

1. **Saved logins are per person.** A browser profile (ADR-20261128180713 §2)
   belongs to the account that first named it. A team that wants its agents
   to use the company's logged-in session must share one person's account or
   log in again in every member's profile.
2. **A session cannot be capped below the plan.** `lifetime_s` exists on
   `POST /v1/sandboxes`, but `gregale_browser` sessions always take the plan's
   lifetime, the CLI has no lifetime flag, and nothing caps a session's
   actions below `SandboxBrowserActionsMax` (500 on Pro). A customer running
   many agents cannot bound what one runaway agent does.

The owner chose org-owned profiles and a customer-set cap of time and
actions. A dollar cap was not chosen: billing stays RAM-seconds (§4.7), and
time is what RAM-seconds bill.

## Decision

### 1. A profile belongs to an account or an organization

- An organization profile is a `sandbox_browser_profiles` row whose
  `account_id` is the organization's resource namespace (`org.ID`), as
  secret groups do (ADR-20261130214124 §1). Only an organization that owns its
  resources holds profiles (`409 browser_profile_ownership_required`
  otherwise). The foreign keys of `sandbox_browser_profiles` and
  `sandbox_browser_profile_saves` move from `accounts` to
  `resource_namespaces`, as secret groups' do.
- Personal profiles do not change: one is created the first time a session
  names it.
- An organization profile is created explicitly by an owner or admin
  (`POST /v1/orgs/{organization}/browser-profiles` with `{"name"}`) and starts
  empty. A session that names one that does not exist is refused
  (`404 browser_profile_not_found`), so a typo by a developer never creates
  a profile.
- The organization's plan bounds its profiles
  (`SandboxBrowserProfilesMax`), their size (`SandboxBrowserProfileMaxMB`),
  idle deletion (`SandboxBrowserProfileIdleDays`) and the stored-bytes quota a
  save reserves against (`SandboxSnapshotBytesPerAccount`).

### 2. Members use them from their own sessions

- A session names one with `browser_profile: {"name", "mode", "org": "<slug>"}`.
  The session stays the member's own: it runs, counts and bills under the
  member's account, as every sandbox does today. Only the profile belongs to
  the organization.
- apid checks, at admission, that the caller is a current member allowed
  `org.use_browser_profiles` (owner, admin, developer), that the organization
  owns its resources and is not suspended, and that an organization API key
  addresses that organization. A viewer or billing member cannot load the
  company's logins.
- One writer at a time still holds (`browser_profile_in_use`): two members'
  `read_write` sessions on one org profile cannot both save. `read_only` is
  open to any number of sessions.
- Removal from the organization stops new admissions. A session already
  running keeps its profile until it ends; an owner who needs it gone at once
  closes that session (ADR-20261128180713 lists holders by session).

### 3. Organization routes and permissions

- `GET /v1/orgs/{organization}/browser-profiles` lists the profiles
  (`org.read_browser_profiles`: owner, admin, developer, viewer), with
  `in_use_by` as today.
- `POST /v1/orgs/{organization}/browser-profiles` creates one and
  `DELETE /v1/orgs/{organization}/browser-profiles/{name}` deletes one
  (`org.manage_browser_profiles`: owner, admin). A delete is refused while
  a session holds the profile, as today.
- The three actions join `pkg/authz`. Audit events:
  `sandbox.browser_profile.created` and `.deleted` carry the organization,
  and admission's `sandbox.created` names the org profile.
- CLI: `gregale sandbox browser profiles list|create|rm --org <slug>` and
  `gregale sandbox session create --browser --profile <name> --profile-org <slug>`.
  SDKs: `browserProfile: {name, mode, org}` / `browser_profile={"org": ...}`.

### 4. Customer-set caps per session

- `POST /v1/sandboxes` gains `max_actions` (browser sessions only), between 1
  and the plan's `SandboxBrowserActionsMax`. It is stored on the session
  (`sandbox_sessions.max_actions`, NULL = the plan's). Recording an action
  past it is refused with `SandboxBrowserActionsMax`'s limit problem whose
  limit is the session's, in the same statement that takes the action's seq
  (no race). Forks keep their source's `max_actions`.
- `gregale_browser` `open` gains `lifetime_s` (at most the plan's
  `SandboxMaxLifetimeSec`) and `max_actions`. Its idle close stays the plan's.
- The CLI's `sandbox session create` gains `--browser`, `--record`,
  `--lifetime` and `--max-actions` (it could not start a browser session
  before); the SDKs gain `maxActions` / `max_actions` beside their existing
  lifetime options.
- A session that reaches its lifetime ends `expired` as today; one that runs
  its actions stays open for reads (results, recording, live view) until its
  idle close, as at the plan's cap. No new outcome or state is added.

## Consequences

- Teams share logged-in sessions without sharing an account, and owners
  decide who may change them.
- An organization profile's archives are sealed and stored as personal ones,
  under the organization's key prefix. agentd reserves a save against the
  profile's owner, not the session's account, and names that owner on the
  start (`owner_id` on schedd's `SandboxBrowserProfile` and vmmd's
  `RunSandboxBrowserProfile`); vmmd checks the archive's key against it
  rather than the session's account. Empty means the session's account, so
  a schedd or agentd from before the field keeps personal profiles working;
  an old vmmd refuses an org profile's saved archive until it is upgraded.
  Nothing in the guest changes.
- With the foreign keys on namespaces, deleting an account or organization
  no longer cascades its profile rows away (leaving their archives behind):
  a trigger asks for them to be deleted, and agentd's sweep removes rows and
  archives once no session holds them.
- Hourly sandbox storage metering (`sandbox_storage_hours`, dark) keys
  accounts and leaves organization profiles out. Metering them waits for
  organization storage metering; nothing bills stored bytes yet.
- Organization routes authorize with `AuthorizeOrgAction`, so a refused
  member leaves `authz.denied` evidence. Admission holds an organization
  profile under the organization's lock as well as the member's.
- The cap is one integer per session and a `least()` in one statement.

## Alternatives considered

- **Share a personal profile with named members.** Rejected by the owner: an
  org's logins should not depend on one member's account staying.
- **Organization sandbox sessions.** Sessions are personal on every route
  today; moving them under organizations is a larger change (billing,
  concurrency, previews) than sharing the profile.
- **A dollar cap.** Rejected by the owner; time bounds RAM-seconds.

## Rollout

Expand migration first (FK swap, `max_actions`), then apid/agentd, then CLI
and SDKs. Organization profiles ride the existing `browser_profiles` switch.

# ADR-20261205155648 · Protected environments hold developers' changes for approval

- **Status:** accepted (decisions by the owner, 2026-12-05); built in slices behind the `protected_environment_approvals` flag
- **Date:** 2026-12-05
- **Scope:** `pkg/state` (held changes), `pkg/apid/envapproval` (hold, approve, apply), `pkg/apid/apidserver` (routes, deploy and config guards, approval page), `meterd` (notifications), `cmd/gregale` (`environment change …`), `pkg/api/limits.go`, `docs/`
- **Amends:** ADR-20261019071733 amendments 9–12 (a protected non-production environment refused every direct release, release-set change, configuration write and feature-flag change)
- **Uses:** ADR-061 (organization roles), ADR-20261020085706 (release approvals, its notification events and approval page), ADR-20261021152201 (staged releases that start later), ADR-1446 (the default rollout), ADR-20261129100000 (organization-owned API keys)

## Context

A team with change-control duties wants a developer's change to production to
wait until an owner or admin approves it. Gregale has pieces of this, but not
the whole:

- **Release approvals** (ADR-20261020085706) are set per app, cover only the
  production lane, and wait inside the canary, after the first users already
  reached the release. They do not cover configuration, secrets, rollbacks,
  scaling or routing.
- **The `protected` flag** on a project environment (ADR-20261019071733
  amendments 9–12) applies only outside production, and it refuses every
  direct release and configuration write, the owners' too: changes reach the
  environment only through an approved project plan or promotion. Any member
  who could update the project could switch it off.

## Decision

The owner decided these on 2026-12-05.

1. **One meaning of `protected`.** A protected project environment holds a
   developer's change until an owner or admin approves it. Owners and admins
   act directly. Developers are held instead of refused, and owners and
   admins may deploy and configure the environment directly. Approved
   project plans and environment promotions stay valid ways
   in: their approval is an owner's or admin's decision already. With the flag
   on, this replaces amendments 9–12.
2. **Production too.** Any project environment can be protected, production
   included. A held production release that is approved then follows the app's
   release-approval policy (ADR-20261020085706) in its canary as before.
3. **Who waits.** A signed-in developer's change waits. An owner's or admin's
   change applies at once. In a personal account the one person is the owner,
   so nothing waits there.
4. **Keys wait like a developer.** A change made with an API key or a CI deploy
   bearer waits, unless the key belongs to an organization, its creator is an
   owner or admin when the change is made, and it carries the new
   `protected_environments:direct` scope. Only owners and admins may create a
   key with that scope (only they may create organization keys at all). A
   personal account's keys act as the owner. A key that acts as its holder
   (an account key, or one bound to the holder's personal organization, as
   `gregale login` mints) is the person, not a key: it carries its holder's
   role here, so an owner deploying from the CLI acts directly.
5. **What is held.** In a protected environment these wait:
   - deploys of every kind (source, image, Git ref, tarball, upload session,
     project apply, GitHub push), giving a staged release traffic, release-set
     publish, activation and rollback, and promotions into the environment;
   - rollbacks a person or key asks for;
   - setting, unsetting and rotating environment variables and secrets,
     linking or unlinking secret groups, replacing the project environment
     configuration, and changing, rolling back or promoting feature flags;
   - scaling, traffic splits, domain and route changes.

   Never held, so incident response stays fast: lowering traffic, aborting a
   rollout, automatic rollbacks (the canary breaker, health and release gates),
   pausing or parking an app, and anything an owner or admin does.
6. **A held deploy builds now and waits before any traffic.** The build and
   the release command run as usual; the release is staged with no traffic
   (like `--no-traffic`). Approval unlocks the staged release, and the
   approver's CLI or approval page starts it at once through the ordinary
   promote (`POST /v1/deployments/{id}/promote`), so a held release meets
   exactly the checks any staged release meets when it starts: the
   break-glass pause, freezes, the app's release approvals and its bindings.
   If that start is refused (a freeze, say), the release stays approved and
   staged, and anyone who may deploy can start it later. Until it is
   approved, a developer cannot give it traffic by hand. A newer held deploy
   of the same app and environment supersedes an older pending one, which
   cannot be approved any more.
7. **A held configuration change applies on approval.** The request records
   the change; secret values are sealed in it as they are at rest and never
   shown to the approver, who sees the keys and whether each value changes.
   If a key it changes was changed by someone else after the request, the
   approval refuses and the developer asks again.
8. **Deciding.** An owner or admin of the organization approves or rejects a
   held change, with an optional comment (a rejection needs a reason). The
   decision needs a person: organization API keys cannot approve; the
   holder's own login key can. The requester cannot approve their own change.
   A GitHub push records the pushing GitHub login, which is not linked to a
   Gregale account, so this check cannot see a pusher who is also an owner
   or admin. A pending change expires after
   `api.ProtectedChangeTTLDefault` (72 h; the environment can set 1 h to 14
   days). The deployment, or the configuration history, keeps the requester as
   its author; the audit log and the change record the approver.
9. **Seeing and being told.** `GET /v1/projects/{project}/environments/{env}/changes`
   lists held changes; each has a page at `/dashboard/changes/{id}` where an
   owner or admin decides under their own session. The environment can name
   up to `api.ReleaseApprovalNotifyChannelsMax` Slack or email channels; meterd
   delivers `requested`, `approved`, `rejected` and `expired` events through the
   release-approval event path. The requester also gets the outcome by mail.
10. **Protecting needs `manage_project_security`.** Protecting or unprotecting
    an environment, and changing its expiry or channels, needs an owner or
    admin. Unprotecting does not apply pending changes; they stay pending until
    decided or expired.
11. **CLI.** `gregale environment protect|unprotect <env> [--project P]`,
    `gregale environment change list|get|approve|reject`. A held command
    prints the change's id, its page and the approve command, and exits 0
    with `held: true` in `--json` output; `--wait` waits for the decision.

### Slices

1. Protection rules (decisions 1–4, 10), held deploys and promotions
   (5–6), deciding (8), listing and the page (9), CLI (11). Flag
   `protected_environment_approvals`; with it off, today's behaviour is
   unchanged. Built: every deploy path (source, image, Git ref, tarball,
   upload session, GitHub push) holds; giving a staged release traffic
   (traffic, promote, rollback to it, release-set activation) waits for its
   approval; release-set publish and activation are refused to developers
   until they can be held. The held change's routes live under the project
   environment (`…/environments/{env}/changes[/{id}[/approve|/reject]]`,
   personal and organization paths); `--json` output carries
   `held_change`. Turning the flag off approves nothing: a release with an
   unapproved held change still waits for a developer. A held GitHub push
   keeps the default rollout's first-wake 5xx rollback for when it starts.
   A held deploy whose `gregale.yaml` would change an app setting is
   refused (amendment 1). Slice 1b built the rest of decisions 8, 9 and 11:
   an environment's own expiry (`change_expiry_minutes`, 1 h–14 days) and up
   to five notify channels on `PATCH …/environments/{env}`
   (`gregale environment protect --expires-in --notify`); the
   `environment_change_requested|approved|rejected|expired` events through
   the release-approval event path (`release_approval_events`, delivered by
   meterd), with expiry announced once by an apid sweep that claims each
   expired change; mail to the requester on a decision or expiry; and
   `--wait` on `gregale environment change get`, which the held deploy
   prints, since a held deploy has already returned (amendment 2).
2. Rollbacks. Built (amendment 5): app rollbacks, plain and checked, are
   held; database-restoring and project rollbacks are refused until they can
   be held.
3. Configuration, secret and feature-flag changes (7). Built (amendment 6):
   held, applied when the requester repeats the request once approved.
4. Scaling and routing. Built the same way (amendment 6).

## Amendment 1 (2026-12-08): held deploys refuse setting changes

A deploy's `gregale.yaml` settings are written to the app when the deploy is
made, before its release exists, so a held deploy would change the app before
anyone approved it. Until slices 3–4 can hold those settings, a held deploy
whose `gregale.yaml` would change any of them is refused with
`project_environment_approval_required`, naming what would change: labels,
protection, lifecycle, scaling policy, retry policy, database and queue
bindings, work policies, edge rules, crons and triggers outside production,
and event subscriptions. Labels and protection are checked before anything is
written; the rest are staged and undone. A held deploy whose settings match
the app's passes, so a team that changes settings through an owner or admin
keeps deploying through approval. Release-tied staging is not a setting: a
production release's crons and event subscriptions cut over with the release
when it is approved and started. A held GitHub push is refused the same way;
its function settings were already left out of a release staged without
traffic, and env changes in a protected environment were already refused.
The owner chose refusing over holding the settings with the release, which is
the work of slices 3–4.

## Amendment 2 (2026-12-08): where `--wait` lives

Decision 11 put `--wait` on the held command. The deploy commands share flag
sets across several source paths and finish once the release is staged, so
`--wait` lives on `gregale environment change get <project> <env> <id>`,
which a held deploy prints next to the approve command. It waits until the
change is decided or expires (or `--timeout`), and exits 3 when it stops
with the change still pending.

## Amendment 3 (2026-12-16): the CLI login reaches company projects and apps

Decision 4 has an owner deploy from the CLI and act directly, and decision 11
has an approver run `gregale environment change approve`. Neither could
happen: the key `gregale login` mints is bound to the holder's personal
organization, and project and app authorization (`projectaccess`,
`appaccess`, #4982) answers 404 to any key bound to another organization.
The approvals journey found it on prod: an owner's
`gregale --org acme deploy --project` answered "no such project resource".

The owner chose to let only that key through. A key labelled `cli-login`
(a label no customer key may take, `reservedKeyLabelProblem`), bound to the
caller's personal organization, with no app or project limit, reaches a
company organization's projects, apps, buckets, secret groups and browser
profiles with the caller's membership and role, as a browser session does,
and app inventories list the company apps a session would see
(`authmw.LoginKeyActsAsPerson`). On those resources every other key bound to
the personal organization, MCP login keys and the holder's own keys
included, still stops at it; company keys remain the way to give automation
company access.

Organization routes themselves (`/v1/orgs/{slug}/…`: members, keys,
settings) already admit any key bound to the holder's personal organization
(`keyMayActOnOrg`), and decision 4 counts any such key as the person
(`keyActsAsHolder`). This amendment leaves both as they are; narrowing them
to the login key is a separate decision, taken in ADR-20261129100000
amendment 1.

## Amendment 4 (2026-12-16): one guard refuses what cannot be held yet

Decision 5 holds config, secret, flag, scaling and routing changes, and the
Consequences ask for one guard with a test that fails when a write route
skips it. Until slices 3–4 hold those changes, apid refuses them in a
protected environment to anyone who would not act directly (decision 4) with
`project_environment_approval_required`, as Amendment 1 does for a held
deploy's settings. The guard (`protectedChangeGuard`) sits in the app and
project authorization chain and only acts while
`protected_environment_approvals` is on for the account and the target
environment is protected.

It covers app env and secret writes, config rollback, app settings, scaling
and route fixes, and project environment secrets, config, flags, flag
rollback and rollout promotion, and workload routes. Pausing and maintenance
mode are never held (decision 5) and pass. Routes decision 5 never holds
(aborts, automatic rollbacks, pause, owner and admin actions) or that their
handlers gate (deploys, promotions, release sets, and from amendment 5
rollbacks) are listed as exempt with a reason. `TestProtectedChangeRoutesCoverHeldFamilies` fails
when a new write route in those families is in neither list. Domains,
traffic splits and secret-group links live outside the app and project
prefixes and are not covered yet.

## Amendment 5 (2026-12-16): held rollbacks (slice 2)

Decision 5 holds rollbacks a person or key asks for. Before this, a
developer's rollback to a release that had served before was not checked at
all; only a release that never served met the held-traffic check.

With the flag on, a rollback (`POST /v1/apps/{slug}/rollback`, plain or
checked) by someone who does not act directly in a protected environment
records a held change of kind `rollback` and answers
`428 environment_change_approval_required` with the held change, as a held
request does (Amendment 6); nothing moves. A 428, not a 202, so a client
that predates held changes reports the rollback as not done. The change names its target release in its
own column (`rollback_deployment_id`, `rollback_to` in the API), so a
release running beside this one never takes it for a held deploy, and its
summary records the release serving when it was asked for. A newer held
rollback of the same app and environment supersedes the older pending one;
two asked for at once both land, the later superseding the earlier.

Approving it does not run it. As with a held request (Amendment 6), the
requester repeats the rollback (`--wait-for-approval` does so on its own),
and it applies once: only while the release it replaces still serves, within
the environment's change expiry from the approval, and only if this approval
was not used. The rollback path claims the approval just before it applies
(`applied_at`, audit `environment.change_applied`) and gives it back when the
rollback fails, so a failed attempt can be retried and a finished one cannot
be replayed, even after the replaced release serves again. The approver's
CLI no longer runs it: a rollback run later by someone who acts directly
would not check that the release it replaces still serves, and would drop a
checked rollback's reason and release acknowledgement.

Automatic rollbacks (the 5xx breaker, post-release watches, route monitors,
event-watch rollbacks) carry no caller and never wait. A rollback that
restores databases, a project rollback and a project rollback's undo cannot
be held yet; in a protected environment they are refused with
`project_environment_approval_required` to callers who do not act directly,
as Amendment 4 does for configuration. An approved plain rollback never
stands for them: the approver did not see a database restore or a project
rollback. With the flag off nothing changes.

Channel notices go through the release-approval event outbox, which keeps
one event per release and event name, so a second held rollback to the same
target in the same state is announced to channels only once; the requester
is still mailed each decision.

## Amendment 6 (2026-12-16): held requests apply when repeated (slices 3–4)

Decision 7 had a held configuration change record its values, sealed, and
apply them on approval. Applying a stored request inside apid means
replaying it as the developer past checks the original request already met
(MFA, scopes, verification) with no session behind it. The owner chose the
model agent approvals use instead (ADR-20261104140058): nothing is stored
but the request's fingerprint, and the requester repeats the request once it
is approved.

In a protected production environment, while the flag is on, every write
route the guard lists (Amendment 4) holds for a caller who does not act
directly: app variables and secrets (set, delete, batch, rotate, undo,
rotation), config rollback, app settings other than pause and maintenance
mode, scaling and route fixes, and the project environment's secrets,
configuration, feature flags, flag rollback and rollout promotion, and
workload routes. Kinds are `config`, `scaling` and `routing`. This replaces
Amendment 4's refusal; the guard and its coverage test stay.

- The request answers `428 environment_change_approval_required` with the
  held change and `environment_change_path`, where its status is read.
  Nothing changes.
- The change keeps the request's fingerprint (method, path, query and a
  SHA-256 of the body) and a summary the approver sees: the route, the path,
  the names it touches (variable, secret, flag or workload names) and the
  body's top-level field names. It never keeps a value, so decision 7's
  "whether each value changes" is not shown.
- Asking again with the same request while it is pending returns the same
  change. A different body is a different request.
- Once approved, the same requester (the person, or the account that
  minted the key) sending the same request applies it, once, within the
  environment's change expiry from the approval. The guard claims the
  approval (`applied_at`) before the handler runs and gives it back unless
  the handler succeeds, so a repeat refused further in (a missing scope, a
  validation error, a failure) can be repeated again; a success records the
  audit event `environment.change_applied`. Any later repeat asks anew.
- With `--wait-for-approval` the CLI waits for the decision and repeats the
  request itself, as it does for agent approvals. Without it, the developer
  runs the same command again after approval. A command whose body changes
  on every run (the batch variable endpoint carries a fresh `request_id`)
  must use `--wait-for-approval`.
- Decision 7's refusal when a key changed after the request is dropped: the
  repeat applies the request as any direct write would, after an owner or
  admin saw it.
- Channel notices need a release (the release-approval event outbox is
  keyed by release), so held requests are announced to the requester by mail
  only; channels list them through `environment change list`.

The guard reads an app route's environment from the query parameter its
handler reads, and only that one: `scope` for variables, secrets and config
rollback, `environment` for settings and scaling, none for route fixes. A
parameter the handler ignores cannot make a production write look like
staging.

Protected environments other than production keep their own rule: their
configuration changes only through an approved plan or promotion, for
everyone. A request too large to fingerprint (over the JSON body limit), or
with no requester account, is still refused to non-direct callers.

## Rejected alternatives

- **A second setting next to `protected`.** Two overlapping ideas ("protected"
  refuses, "requires approval" holds) for customers to tell apart. The owner
  chose one meaning.
- **Holding inside the canary, as release approvals do.** Users would reach an
  unapproved release. The approver sees a built release, its commit and its
  checks instead.
- **Holding before the build.** The approver would approve a commit that may
  not build, and the developer would wait twice.
- **Keys following their creator's role.** A CI key an owner created years ago
  would skip every gate. A key acts directly only when an owner or admin gave
  it that power explicitly, and only while its creator still holds the role.
- **Holding owners' and admins' changes too (four eyes).** Slower for small
  teams; the owner chose developers only. A later policy can add it.

## Consequences

- Teams that protected a staging environment see a behaviour change once the
  flag is on: owners and admins can deploy there directly, and developers are
  held instead of refused. The release notes say so. A production that was
  already marked protected, which had no effect on direct releases until
  now, starts holding developers' deploys too.
- Every path that releases or configures an environment must ask one guard
  (`envapproval.Decide`) whether to apply, hold or refuse; slices add their
  paths to its table, and a test fails when a write route skips it.
- Held deploys keep a staged release, and its build artifacts, until they are
  decided or expire.

# ADR-20261129140000 · Moving a project and its resources into another organization

- **Status:** accepted (2026-11-30)
- **Date:** 2026-11-29
- **Amends:** ADR-202610171904 (organization resource lifecycle: an app's
  organization is fixed at creation).

## Context

Teams start on a personal account and later create an organization. Nothing
moves what they built: apps, their projects, managed Postgres databases,
caches and domains keep the organization they were created in. The schema
enforces this on purpose. Several triggers refuse an `org_id` change on apps,
their core children and projects, and a project may not hold apps of two
organizations. Billing, quotas, storage namespaces and runtime caches all
assume it. The owner chose (2026-11-29) to move apps together with their
resources.

## Decision

1. **The unit is a project.** A project moves with every live app in it, its
   environments, and the resources bound to those apps: managed Postgres
   databases, managed caches, custom domains, crons, queues, object buckets,
   alert rules, environment variables and sealed secrets. A standalone app
   (no project) moves on its own, one app at a time, with the same bound
   resources; it does not have to be put in a project first. A resource shared with an app that stays
   behind (a database bound to an app in another project, a cross-app
   binding to an app that is not moving) refuses the move and names it.
2. **Who.** The caller must be an owner or admin of the source and an owner
   or admin of the target, signed in in a browser with a recent sign-in
   (step-up), like ownership transfer (ADR-20261128150000). The CLI hands
   off to a dashboard confirm page that lists everything that moves.
3. **Fit before move.** The target plan must fit the moved apps and
   resources (app count, RAM per app, databases, caches, domains, crons,
   pending usage limits) after the move; otherwise 409 names each limit, as
   a plan downgrade does (ADR-20261128120000).
4. **One transaction, one cut-over time.** A stored procedure locks the
   project, its apps and resources and both organizations, rewrites `org_id`
   on the project, apps, their core children and bound resources, and
   records the move (`org_resource_moves`: who, when, from, to, every row
   moved). The org-immutability triggers accept the change only inside that
   procedure (a transaction-local setting it alone sets). `account_id`
   storage namespaces, encrypted bytes, provider resource IDs and runtime
   identities do not change (ADR-202610171904). Rows that record what
   happened (usage, invocations, instances, builds, activity, standards
   evidence) keep the organization they had. The target's app quota fence is
   taken before any project or app row lock, in the order app creation takes
   them.
5. **Billing and usage.** Usage up to the cut-over stays with the source;
   usage after it belongs to the target's billing subject. Replaying a
   minute never moves it. The source's open period is settled normally.
6. **Runtime.** The move notifies the owners' caches (`schedd` owner cache,
   gateway route policy, quota caches) by `pg_notify`, so admission and
   routing use the target's plan from the next request. Running instances
   keep running.
7. **Audit.** Both organizations' activity feeds record the move; the
   owners of both are mailed.
8. **No undo window; moving back is the undo.** A move is final when its
   transaction commits. To undo it, an owner or admin of both sides moves the
   project or app back, with the same checks (rules 2 and 3). Nothing stays in
   a pending state, and usage keeps the owner it had at each minute (rule 5).
9. **Namespaces decide personal targets.** A project and its apps keep their
   `account_id` storage namespace (rule 4), and a personal account only holds
   resources in its own namespace. So a move into a personal account is
   allowed only for resources in that person's namespace: moving a personal
   app back home always works, but an app another member created in a shared
   organization can only move to another shared organization. The refusal
   names the namespace owner.

## Slices

1. ADR, `org_resource_moves`, the move procedure for a project or a
   standalone app with core children only (refuses bound managed resources), the fit check,
   and `POST /v1/orgs/{slug}/moves` behind a flag. Memstore parity, PG
   contract tests.
2. Managed Postgres databases and caches move with their apps. A database
   moves when every live binding it has is to a moving app, with its backup
   schedules; the move refuses a database shared with an app that stays, a
   restore source or copy split by the move, a running restore drill, a
   backup schedule writing to a bucket that stays, and a cache grant between
   a moving and a staying app. Caches have no organization of their own and
   follow their app. The target plan must include managed PostgreSQL, each
   database's class, and the databases within its limit, checked in the
   move's transaction; pooled storage over the target's ceiling is handled
   as for any plan change.
3. (a) Crons, custom domains and alert rules follow their app; a domain that
   redirects between a moving and a staying app refuses the move. The move
   locks the apps' namespaces before the target organization, as cron
   admission does, and checks crons and alert rules per app and per billing
   subject against the target plan after the rows move. (b) Object buckets
   and queue bindings follow their app; their ownership triggers accept the
   change only inside a recorded move of that app. Object storage usage and
   queue backlogs are kept per `account_id` namespace, so neither bill nor
   quota changes hands. A project held for an environment clone, or a queue
   binding an enforcing Git source manages, refuses the move until it is
   released.
4. Dashboard confirm page, CLI hand-off (`gregale project move --to-org`,
   `gregale app move --to-org` for a standalone app),
   docs, journey. apid serves the confirm page
   (`/dashboard/orgs/{slug}/move`) like the ownership transfer page. It
   first sends the move with `dry_run`, which runs every check in the move's
   transaction and rolls it back, and lists the apps and databases that
   would move. `from_org` may be omitted: an app is found by its slug, a
   project in the caller's personal account. Both organizations' owners and
   the actor get the organization security notice mail for the move.
5. Flag on.

## Amendment 1 (2026-12-01, review of slices 1–4)

- **Source must be in good standing.** Nothing moves out of an organization
  that is suspended, past due or being deleted, or out of a personal account
  whose owner's account is not active: a move must not get around a hold.
- **Only the source's databases move.** A database held by another
  organization is never taken; that organization did not agree. Bindings
  already keep a database in its app's organization, so a binding across
  organizations (only possible in old rows) blocks the move. A source being
  deleted and kept only for its restore copies moves with a copy that moves.
- **Allowances count as creation counts them** (amends slices 2 and 3):
  databases, crons and alert rules count against the target organization's
  plan once it has adopted resource ownership, otherwise against each
  namespace account and its plan, with the counts creation uses. A move
  where neither organization has adopted changes no subject, so it checks
  none of these (an account already over a limit can still move).
- **Locks.** Both organizations are locked FOR UPDATE in id order before the
  quota fence, so moves in opposite directions queue; a deadlock or
  serialization failure answers as a concurrent change. The fit reads the
  apps again after the procedure locks them.
- **Deleted apps** in a project move with it (the project stays whole and a
  restore finds them there) but block nothing and are not listed.
- An app from before organizations (org_id NULL) is in its creator's
  personal organization.
- **The actor is checked again under lock.** With the source locked, the
  move re-reads the actor's source membership FOR SHARE (or the personal
  owner), so a removal or demotion either waits for the move or refuses it.
  The organizations are locked FOR NO KEY UPDATE, which leaves the key-share
  locks a deploy's foreign keys take free.
- **Exports.** Finished managed PostgreSQL exports follow their database;
  one still queued or running blocks the move until it finishes.
- A dry run records nothing, so it answers without an id or time.
- **Checked rows are the moved rows.** If an app joins or leaves the
  project, or a database binding changes, between the checks and the
  procedure's row locks, the move is refused and nothing moves; trying
  again checks what is there.
- An ownership trigger that refuses a rewritten row answers 409, not 500.

## Answered questions (owner, 2026-11-30)

- Standalone apps move one at a time, without first being put in a project
  (rule 1).
- There is no undo window; moving back is the undo (rule 8).

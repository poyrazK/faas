# PR preview databases

A [PR preview](preview-environments.md) of an app that uses managed PostgreSQL
can get its own database: one per pull request, migrated by the PR's release
command and deleted with the preview. Code under review then never writes to
production's data. This is a preview capability
([ADR-20261102123523](adr/20261102123523-pr-preview-databases.md)).

## Turn it on

The setting belongs to the production database, never to the pull request:

```sh
gregale postgres previews set orders empty   # each preview gets an empty database
gregale postgres previews set orders copy    # each preview gets a copy of orders
gregale postgres previews set orders masked --policy preview-policy.json
gregale postgres previews set orders off     # previews get no database (the default)
```

Over the API: `PUT /v1/postgres/databases/{id}/previews` with
`{"previews": "empty"}`.

- **`empty`**: the database starts empty. The PR's release command creates
  its schema, so a preview also checks the PR's migrations.
- **`copy`**: the database is a copy of the production database as of the
  preview's setup. Later pushes keep the copy and what the preview wrote to
  it. It needs the production database's restore window. Anyone who can open
  a pull request runs code that can read the copy, so use `copy` only when
  that is acceptable for the data.
- **`masked`** gives new PR environments a fresh native PostgreSQL database
  populated by an administrator-approved masking policy. It is available for
  personally owned native databases. Use the same JSON policy format as
  [manual masked branches](postgres.md#masked-branches).
- **`off`**: previews get no database. Preview databases that already exist
  are removed with their pull requests.

### Configure masked previews

Save the policy from a database administrator's session. Gregale stores it
on the source database and pins its revision when it creates a preview
database. Policy updates apply to new preview databases. Later pushes reuse
the existing masked database and keep its writes.

For the API, send `"previews": "masked"` and put the policy in
`masking_policy` on the same request.

Switching a source to `masked` requires removal of its existing empty and
full-copy preview databases. Delete them before changing the setting, or
close the affected PRs and wait for their preview grace period to end. While
a masked copy is provisioning, its deployment waits and its bindings
withhold credentials. A failed validation blocks deployment. Fix the policy
and recreate the failed preview database to retry with the new revision.

## What the preview sees

Each binding the production app has to the database, in the scopes
production serves, is given to the preview with the same environment key and
access, bound to the preview's database instead. An app with `DATABASE_URL`
and a `migration` binding as `MIGRATION_DATABASE_URL` gets both in its
preview, so the release command migrates the preview's database through
`MIGRATION_DATABASE_URL` while the app serves through `DATABASE_URL`. See
[managed PostgreSQL](postgres.md) for release commands and binding access.

A deployment into a preview waits while its database is provisioned, so the
release command finds its URL. On a push to a pull request the build waits,
and if the database cannot be set up, the pull request shows why.
`gregale preview create` waits too, up to its `--timeout`. Over the API, a
source deployment into the preview answers `503 preview_database_provisioning`
with `Retry-After` until the database is ready; send it again after that
delay.

## Check both releases against a migration

The migration and rollback starter runs an upgrade check in GitHub Actions.
It creates a disposable PostgreSQL database for each attempt, applies the
exact base commit's migrations and synthetic fixtures, and runs the candidate
migration. Then it checks the previous and candidate runtimes against the
upgraded database. The workflow uses its own PostgreSQL service container.

Use the run and attempt from the GitHub job summary to read the result. The
optional commit pair rejects a result for a different base or candidate.

```sh
gregale --json postgres migration status 123456.2 --repo acme/orders
gregale --json postgres migration status 123456.2 --report report.json \
  --base-sha "$BASE_SHA" --head-sha "$HEAD_SHA"
```

The command uses GitHub CLI to download the artifact when `--report` is
omitted. It returns the verdict, schema change names, and step log names.
The artifact contains the full schema diff and logs.

## Run a managed SQL rehearsal

The managed pilot accepts a SQL plan for one app and one source database with
a ready migration binding. It uses an empty development database in the
source's region and PostgreSQL major version. It takes one database slot
while the target exists. The source database provides placement metadata.

The plan supplies `attempt_id` and `source_database_id` as UUIDs, `base_sha`
and `head_sha` as full commit SHAs, ordered SQL arrays `base_migrations` and
`head_migrations`, synthetic `fixture_sql`, and one boolean query each in
`base_smoke_sql` and `head_smoke_sql`. The migration and rollback starter can
build this plan from two committed revisions. The managed pilot runs the SQL
and both smoke queries, using separate migration and runtime roles.

```sh
gregale --json postgres migration run --app my-api --plan rehearse.json --wait
gregale --json postgres migration status "$RUN_ID" --app my-api
```

Retry the same plan to retrieve the same run. Use a new attempt ID to run
again on a new database. A run can wait in the queue for up to one hour.
Once a worker starts it, it has 15 minutes to finish. Cleanup starts when
the run finishes or expires. The result stays readable for 14 days after
cleanup. With `--wait`, the CLI waits up to 76 minutes by default. Set
`--wait-timeout` to change that limit. Stopping the CLI leaves the run
available by ID. Migration SQL must finish its transactions before the
smoke checks. The result includes any recorded smoke outcomes and SQLSTATE.

Operators enroll pilot accounts through
`FAAS_MANAGED_POSTGRES_REHEARSAL_ACCOUNTS`. Starting a run requires
`postgres:manage` and access to the app. Reading it requires `postgres:read`
and access to the same app.

## Rehearse migrations on GitHub pull requests

For an enrolled app in a personal workspace linked to the Gregale GitHub App,
use `migration init` to set up its rehearsal files. The command reads the
app's ready default-environment migration bindings and selects a database.
Use `--database` with a name or ID if more than one qualifies.

```sh
gregale --json postgres migration init --app checkout --root apps/checkout --dry-run
gregale --json postgres migration init --app checkout --root apps/checkout \
  --seed-file synthetic-orders.sql --smoke-file check-orders.sql --apply
```

The preview lists the selected database, file actions, missing inputs, and
next steps. Existing `rehearsal/seed.sql` and `rehearsal/smoke.sql` can be
reused. For new files, supply synthetic fixtures and one SELECT that checks
application data or schema and returns a boolean. Init checks the assertion's
shape locally. The hosted rehearsal executes it and verifies the result.

Init requires `postgres:read` and access to the app. The default is a preview.
A preview exits 0 for `ready` or `needs_input` and 1 for `blocked`.
`--apply` creates the planned files locally and exits 0 for `applied`.
Review and merge `.gregale/postgres-rehearsal.json`, `rehearsal/seed.sql`,
and `rehearsal/smoke.sql` into the linked production branch before the
first migration PR. Commit the ordered migration history under
`migrations/*.sql` with the setup.

Gregale reads the database choice and seed from the base revision. It runs
the base migrations, loads the seed, applies the added migrations, then
checks the base and candidate versions of the smoke query with the runtime
role. Keep applied migration files intact and update your PR from the
production branch when its migration history advances.
The pilot accepts archives up to 16 MiB compressed and 64 MiB expanded,
with up to 32 migrations and 256 KiB of SQL per plan.

The GitHub App adds an advisory **Gregale / Postgres migration** check for
open, ready, same-repository pull requests targeting the linked production
branch. Open or push to a pull request after enrollment to start tracking it.
The check's details link opens the run's authenticated evidence when available. A change to either commit invalidates the previous verdict. The
CLI and MCP verify both commits on read. GitHub refreshes open, opted-in
PRs on the worker's poll, normally within about a minute of a base update.
Changing the app's source directory or the source database's PostgreSQL
major version requires a new rehearsal. If the database or its migration
binding is unavailable during admission, the worker checks again for the
same commits. An expired attempt, a temporary provisioning failure, or a
connection failure during a smoke check gets a new attempt after cleanup
and a retry delay. The earlier result remains readable by its run ID. A
temporary GitHub Checks write failure does not stop the rehearsal.

```sh
gregale --non-interactive --json postgres migration status --app my-api --pr 42
```

Use `status` and `code` in JSON to distinguish a stale pair, a skipped
rehearsal, a capacity block such as `database_quota_exceeded`, and a failed
migration or smoke query. Use the exact run ID to read historical evidence.
Operators enable the pilot with `FAAS_MANAGED_POSTGRES_REHEARSAL_ACCOUNTS` in
apid and forward GitHub deliveries with `FAAS_GITHUBD_AUTOMATION_EVENTS=1`
in githubd. The installation requires repository contents and pull request
read access and Checks write access.

### Check rehearsal inputs before opening a PR

Run preflight from a checkout containing the current production branch and
your committed candidate changes. For a monorepo, pass the app's configured
source directory with `--root`. The optional `--app` labels the report.

```sh
gregale --json postgres migration preflight --app checkout \
  --root apps/checkout --base-ref origin/main --head-ref HEAD
```

Preflight reads local Git objects. It checks the base configuration and
fixture, migration history, smoke files, and input limits with the same
source and plan validators used by hosted rehearsals. It requires neither
Gregale credentials nor a running database. The hosted rehearsal verifies
app and binding eligibility and executes the SQL.

- `ready` means the source can produce a rehearsal plan. Use the reported
  `base_sha` and `head_sha` to identify the pair.
- `skipped` means the base has no opt-in configuration or the candidate
  adds no migration. CI can use this status to decide whether to wait for a
  hosted result.
- `blocked` means preflight could not read or validate the inputs. Fix the
  finding using `code`, `revision`, `path` when applicable, and `next_action`.

Preflight exits 0 for `ready` and `skipped` and 1 for `blocked`. The report
contains metadata and findings without SQL contents.

### Require a passing rehearsal in CI

Supply the full base and candidate SHAs for the change you intend to
release. In GitHub Actions, use the pull request's head SHA for the
candidate. The checkout SHA can refer to a synthetic merge commit.

```sh
gregale --non-interactive --json postgres migration status \
  --app my-api --pr "$PR_NUMBER" --base-sha "$BASE_SHA" --head-sha "$HEAD_SHA" \
  --require-pass --wait --timeout 5m
```

Use the gate on changes where a migration rehearsal is required. Exit 0
requires retained evidence for the exact live pair with both smoke queries
passing. Any other final rehearsal verdict exits 1. In JSON, read `readiness.passed`,
`readiness.status`, and `readiness.code` for the CI decision. The top-level
`status` still describes the current PR. For example, when CI asks for an old
base and the new pair has already passed, `status` can be `passed` while
`readiness.status` is `stale`.

`--wait` polls every five seconds while the tracked PR's verdict is
`pending`. It stops when the live pair differs from the requested pair or a
final verdict arrives. A verified PR can wait for its first webhook and
for recovery from temporary provisioning failures. The default timeout is
five minutes, including status requests. On timeout,
the command exits 3 and sets `wait.code` to `rehearsal_wait_timeout`. An
interrupt exits 130 with `rehearsal_wait_interrupted`. The final JSON
preserves the last observed status and readiness alongside the wait outcome.
If the wait ends before the first response, status is `unverified` with code
`rehearsal_status_unobserved`. Progress goes to stderr. API errors use the
CLI's normal error output. Omit `--wait` for a one-shot gate.

On `stale`, start CI with the current pair. For `blocked` or `failed`, use
the reason code and the run's smoke outcomes, when available, to diagnose
the result. Completed evidence can remain valid after the temporary
database is removed. Use a CI credential with `postgres:read` and access
to the enrolled app.

## Lifecycle

- A preview database is created with its preview: on a push to a pull
  request, or by `gregale preview create`.
- It is deleted and purged when the preview is, with no undo window. Deleting
  a preview database yourself purges it at once.
- Deleting a production database purges its copies first. Empty preview
  databases go with their pull requests.
- `gregale postgres list` shows preview databases with a `preview` field: the
  production database they belong to and the pull request number.

## Limits and capacity

- Preview databases do not count toward your plan's database limit. An
  account may hold at most one per open preview environment and production
  database: your plan's open previews times its databases. The platform
  also caps one account's preview databases at a share of its capacity
  (5%), so on a busy platform you may reach that first; a refusal says
  `managed_postgres_preview_database_limit`.
- When the platform is close to capacity, new preview databases pause
  first (`managed_postgres_new_databases_paused`), so production databases
  can still be created. Existing preview databases keep working.
- Each is a small development database that scales to zero. Empty and masked
  previews use the preview storage allowance, capped at 1 GiB. Masked previews
  are also capped at the source database's storage limit. Full copies keep the
  production database's storage limit.
- Preview databases never take what production needs. They are left out of
  your plan's storage pool, and once your account has used 80% of its
  monthly compute, preview databases are paused and refuse connections
  until the next month, or until overage or an upgrade raises the limit.
  Production keeps the last 20%.
- Databases owned by an organization do not give previews a database yet.

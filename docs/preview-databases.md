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

`copy` and `masked` also let the database's owner start a developer environment
from a copy: `gregale dev --postgres-from orders`. See
[Start from a copy of a real database](gregale-dev.md#start-from-a-copy-of-a-real-database).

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

## Check the target PostgreSQL schema before promotion

Capture a baseline from the approved target database and environment, then
check that target before starting the promotion.

```sh
gregale postgres schema capture orders --app checkout --env production \
  --out approved-schema.json
gregale postgres schema check orders --app checkout --env production \
  --baseline approved-schema.json --json
```

The version 1 baseline pins the database, app, and named environment IDs.
The snapshot records public-schema relations, column types, nullability
and order, primary keys, and index definitions. Save each approved baseline
to a new file. Check reports the objects added, removed, or changed since
that baseline. JSON marks a match with exit 0, drift with exit 1, and an
unverified check with exit 2 and `status: unknown`. Catalog reads that
exceed the response limit also produce `unknown`.

Use credentials with app and PostgreSQL metadata access and `data:read`.
Reading the catalog can wake a suspended database. Treat baseline files
as schema metadata, including literals in index definitions. Run the
check as its own step before the promotion so CI advances only on a match.
Use [a reviewed digest manifest](environment-promotion-postgres-checks.md#check-destination-postgresql-schema-during-preflight)
to include the same check in Gregale's environment preflight.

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

The check annotates migration files with the same lock advisories as
local preflight. Advisories are available after the worker validates the
PR source, including while a rehearsal is queued. The check run is
scoped to the base and candidate commits and app directory so findings
from an earlier pair stay with that pair.

```sh
gregale --non-interactive --json postgres migration status --app my-api --pr 42
```

Use `status` and `code` in JSON to distinguish a stale pair, a skipped
rehearsal, a capacity block such as `database_quota_exceeded`, and a failed
migration or smoke query. Use the exact run ID to read historical evidence.
The CLI and MCP PR-status tool also return `lock_risks` for the verified
pair when analysis is available. Hosted results include up to 50 findings
and report `lock_risks_truncated` if any were omitted. An empty array means
analysis ran and raised no advisory.
Operators enable the pilot with `FAAS_MANAGED_POSTGRES_REHEARSAL_ACCOUNTS` in
apid and forward GitHub deliveries with `FAAS_GITHUBD_AUTOMATION_EVENTS=1`
in githubd. The installation requires repository contents and pull request
read access and Checks write access.

### Probe an index migration with a synthetic writer

Add `.gregale/postgres-lock-probe.json` with `{"enabled": true}` under
the app directory on the linked production branch. The worker probes the
first eligible standalone `CREATE INDEX` on an existing table. Put a
regular btree index on ordinary columns in its own migration file.

In the disposable rehearsal database, a second session holds the table
lock used by a writer. A timed transaction runs the index statement and
rolls back before the regular migration runs. The probe follows a 1,000 ms
lock budget and checks that the synthetic writer is the blocker.

The GitHub check summary, `migration status --pr`, and
`gregale_get_postgres_migration_pull_request` report the advisory probe
outcome for the verified commit pair. JSON includes a `lock_probe` object
with the migration location, resolved table when available, and lock budget.
`contention_observed` means PostgreSQL confirmed the writer blocked the
index until its lock timeout. `no_contention_observed` means the index
statement completed during this probe. `skipped` includes a reason code,
for example `no_standalone_index`. The result describes one synthetic
transaction on the rehearsal database.

### Measure application queries during a migration

Choose queries that use rows in the rehearsal's synthetic seed. Pass
their SQL files to `migration init` with both traffic flags.

```sh
gregale --json postgres migration init --app checkout --root apps/checkout \
  --traffic-read-file read.sql --traffic-write-file write.sql --dry-run
```

The preview validates the workload with the hosted rehearsal's checks
and lists `.gregale/postgres-migration-traffic.json` in the file plan.
Rerun with `--apply` to create it or reuse an existing config with matching
SQL. Merge the file under the app directory on the linked production branch
to enable traffic measurements for later migration PRs.

The workload file contains the two statements.

```json
{
  "read_sql": "SELECT quantity FROM orders WHERE id = 1",
  "write_sql": "UPDATE orders SET quantity = quantity + 1 WHERE id = 1"
}
```

Use one `SELECT` and one `INSERT`, `UPDATE`, or `DELETE`. Gregale runs each
statement as the application runtime role in its own transaction on the
disposable database. Each transaction rolls back. The worker selects the
first candidate migration file with an index or column-type lock
advisory, or the first candidate file when no such advisory was found.

The rehearsal samples the workload immediately before that file and
again while PostgreSQL reports the migration session is active. The
GitHub check, `migration status --pr`, and
`gregale_get_postgres_migration_pull_request` show the result. The JSON
`traffic` object includes the file, the 500 ms workload lock budget,
duration and outcome for each available sample, and whether PostgreSQL
identified the migration session as the blocker. `not_measured` includes
a reason code when the baseline fails or the probes miss the execution
window. The result is advisory and applies to the tested synthetic workload.

Add `"coverage": "all_flagged"` to the workload on the linked production
branch to sample each new file flagged for an index build or potential
column-type rewrite. Gregale uses a fresh baseline for each file and
samples them in migration order. If there are no advisories, it probes
the first eligible file. Each run can probe up to four files.

Hosted PR status also includes `traffic_setup` for the verified base and
candidate commits and app directory. Use it to see whether the workload
is active, needs to land on the base, is disabled, or has an invalid
configuration. `checking` means the worker still needs to verify the
sources. `unavailable` covers pairs whose setup diagnostics could not be
retrieved, including older rehearsals without retained setup or traffic
evidence.

For enabled workloads, `traffic_setup.measurement` gives a reason code and
next action. It distinguishes a queued or running rehearsal from a
completed measurement or a run that could not measure the workload.
The GitHub check shows this guidance for repositories with hosted PR
checks enabled, including setup-only PRs.

### Define named migration traffic workloads

Set up to two named cases in the same traffic policy on the linked
production branch. Each case has one read, one write, and its own optional
budget. Use synthetic rows from the existing rehearsal seed.

```json
{
  "coverage": "all_flagged",
  "workloads": [
    {
      "name": "checkout",
      "read_sql": "SELECT id FROM orders WHERE id = 1",
      "write_sql": "UPDATE orders SET quantity = quantity + 1 WHERE id = 1"
    },
    {
      "name": "inventory-sync",
      "read_sql": "SELECT id FROM inventory WHERE id = 1",
      "write_sql": "UPDATE inventory SET quantity = quantity + 1 WHERE id = 1",
      "budget": { "max_write_extra_ms": 50 }
    }
  ]
}
```

Names start with a lowercase letter and contain up to 32 lowercase letters,
digits, or hyphens. Use unique names. Each case uses the same migration
schedule and runs on a fresh disposable database. Gregale deletes the
first database before provisioning the next. With `all_flagged`, the cap
is four migration files per case. Preflight shows the named schedule
before running SQL. The existing top-level `read_sql` and `write_sql` form
still configures a single unnamed workload.

Hosted checks, CLI JSON, and MCP report `traffic_workloads` with per-case
path, verdict, and available timing and budget evidence. The CI traffic
gate requires passing results for every configured case. A confirmed
violation fails the gate even if another case is unmeasured. If evidence
is missing and no violation was confirmed, the gate returns
`insufficient_evidence`.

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

The terminal and JSON `traffic_setup` results explain workload activation,
including on setup-only PRs with zero new migrations.

- `enabled` means the selected base commit contains a valid workload.
- `pending_base_merge` means a valid candidate workload can take effect
  after it lands on the linked production branch.
- `disabled` means neither commit's rehearsal source includes a workload. Use the
  suggested `migration init` command to set one up.
- `invalid` identifies the file and revision to fix, with a reason code
  and next action.

A valid base workload takes precedence for the selected commit pair.
Preflight uses the top-level `status` for rehearsal readiness. For example,
a malformed candidate-only workload can appear as `traffic_setup: invalid`
on a setup PR whose rehearsal status is `skipped`.

For a ready plan, preflight also checks the new migration files for lock
risks. The advisory `lock_risks` array includes a stable code,
repository-relative path, source line when available, affected table when
known, and a suggested next action.

- `index_build_blocks_writes` flags an ordinary index build on a table
  that may already exist.
- `column_type_change_may_rewrite` flags a type change that may rewrite
  rows or rebuild indexes.
- `migration_lock_analysis_unavailable` marks SQL that the local parser
  could not analyze.

The check recognizes straightforward table creation earlier in the same
file. Use a rehearsal to evaluate data-dependent work and SQL executed
inside function bodies. These advisory findings can accompany a `ready`
plan. With `all_flagged` coverage, `traffic_coverage.files` shows the probe
schedule and any files already marked `unmeasured` by the planner.

Preflight exits 0 for `ready` and `skipped` and 1 for `blocked`. The report
contains metadata and findings without SQL contents.

### Replay migration and smoke failures locally

Use a local Docker engine and pass the PostgreSQL major of the source
database. Keep both commits in your Git checkout.

```sh
gregale --non-interactive --json postgres migration replay --root apps/checkout \
  --base-ref origin/main --head-ref HEAD --major 16
```

Replay starts with the same committed plan as preflight. When it finds new
migrations, it starts a fresh PostgreSQL container, applies the base
migrations and synthetic seed, then applies the candidate migrations.
It runs both smoke assertions on the migrated schema with a separate
runtime role. The command removes its container and data after the run and
uses no Gregale credentials. The first run can pull the selected
PostgreSQL image.

JSON includes `status`, `code`, `phase`, `next_action`, the selected
commits, and the PostgreSQL major. SQL and smoke failures identify the
repository-relative source file from the appropriate commit and include
`sqlstate` when PostgreSQL supplies one. Exit 0 means the replay passed
or the commit pair adds no migrations. Exit 1 indicates a failure or
block. An interrupt exits 130.

Add `--require-traffic-pass` to run the same synthetic read and write probes
and budget evaluator as the hosted rehearsal. Replay uses the workload and
limits from the base commit and selects the same candidate migration as the
hosted check. JSON includes `traffic` and `traffic_budget`. A confirmed
violation reports the affected operation and its limit. Missing workload
evidence or incomplete overlap returns `insufficient_evidence` and exits 1.
SQL and smoke failures take precedence over the traffic verdict. If the
base requires `all_flagged` coverage, local replay uses the same file
schedule as hosted rehearsal and reports `traffic_coverage.files`.

With a named policy, `--require-traffic-pass` runs every case. To reproduce
only one case, use `--workload inventory-sync` with the same root, commits,
and PostgreSQL major. GitHub and MCP include case-specific replay arguments
for confirmed failures.

Replay uses the local image's available extensions. Use the hosted
rehearsal for provider-specific behavior and synthetic writer lock probes.

### Require a passing rehearsal in CI

In GitHub Actions, use the [Gregale PostgreSQL migration check](../.github/actions/postgres-migration-check/README.md).
It runs local preflight from the event's base and head commits, skips
changes without new migrations, and waits for the hosted decision on the
same pair. It writes a job summary and returns the verdict, reason, next
action, and available rehearsal run ID. For a reproducible failure, it
includes a replay command and JSON `replay_args` with the verified app
directory, both commits, and the PostgreSQL major tested by the hosted run.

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

#### Require a passing traffic budget

For migration PRs with a traffic workload on the linked production branch,
use the stricter gate in CI.

```sh
gregale --non-interactive --json postgres migration status \
  --app my-api --pr "$PR_NUMBER" --base-sha "$BASE_SHA" --head-sha "$HEAD_SHA" \
  --require-traffic-pass --wait --timeout 5m
```

`--require-traffic-pass` includes the regular smoke gate. Both the read and
write need successful baselines and samples from the selected migration's
execution window. A lock timeout attributed to the migration fails the gate.
A missing or partial measurement, a timeout without confirmed attribution,
or an older run without retained budget policy yields
`insufficient_evidence`. Use `traffic_setup` and `traffic` to see what is
missing. As with the smoke gate, apply this check to PRs that add migrations.

To cap added read or write latency, include an optional `budget` in
`.gregale/postgres-migration-traffic.json`. The following workload allows
the read to take up to 25 ms longer than its baseline and the write up to
50 ms longer.

```json
{
  "read_sql": "SELECT quantity FROM orders WHERE id = 1",
  "write_sql": "UPDATE orders SET quantity = quantity + 1 WHERE id = 1",
  "budget": {
    "max_read_extra_ms": 25,
    "max_write_extra_ms": 50
  }
}
```

Either limit can be omitted. Each accepts an integer from 0 through 1200 ms,
and a sample exactly at its limit passes. Merge budget changes into the
linked production branch before opening the migration PR. Gregale uses the
verified base revision's workload and limits.

`traffic_budget` includes the status, reason code, and next action in CLI
JSON and MCP. A violation identifies the operation and migration file. For
latency violations, it also gives the observed extra time and configured
limit. Use `readiness.passed` for the combined CI decision. The GitHub
migration check shows the traffic budget in its advisory summary. The
decision covers the tested synthetic queries.

With `all_flagged` coverage, each required file must pass. The CLI, hosted
GitHub check, Action summary, and MCP report each file as `passed`, `failed`,
or `unmeasured`. The required gate returns `insufficient_evidence` when a
probe misses a file, the four-file cap is reached before all required files
are probed, or lock analysis is incomplete. Inspect `traffic_coverage.files`
for per-file codes and `analysis_code` for incomplete analysis. A measured
violation fails the gate even when another file has missing evidence. The
Action's exact-pair replay command reruns the same schedule on local Docker.

### Preview and verify a concurrent index fix

When rehearsal identifies a write lock timeout on a file with an index
advisory, GitHub and `migration status --pr --json` can offer a local fix
preview for the verified commits. The preview supports a standalone, named,
non-unique B-tree index on an ordinary non-partitioned table. Confirm how
the deployment runner executes the file before selecting
`--runner-transaction-mode nontransactional`. A transactional or unknown
mode returns guidance for manual review.

```sh
gregale postgres migration suggest --root apps/checkout \
  --base-ref origin/main --head-ref HEAD --file apps/checkout/migrations/042.sql \
  --runner-transaction-mode nontransactional
```

The command reads committed files and prints a local unified diff. Add
`--verify --major 16`, using your source database's PostgreSQL major, to
compare the committed index and the in-memory draft on two fresh local
Docker databases. Both runs use the base commit's fixture, workload and
budget. Verification probes the same file in both runs, including when
the draft clears the advisory. It requires a reproduced lock timeout,
a passing after-budget with observed overlap, and both smoke assertions
passing in each run. For a named policy, include `--workload` with the case
from the hosted finding. Missing overlap or an unreproduced timeout gives
an inconclusive result. Preview and verification leave your checkout
and commits untouched.

A suggested or verified change exits 0. Manual review, blocked, failed
and inconclusive results exit 1. An interrupt exits 130. JSON includes
the diff when available and the separate before and after replay outcomes.

### Preview a staged column change

If a committed migration widens a nullable `integer` column to `bigint` on
an ordinary table, `migration suggest` can show a staged rollout. The first
supported shape is a standalone type change with a different single-column
primary key and an available shadow column. Gregale checks the committed
base schema and reports cases that need manual review, including known
column dependencies and custom `USING` expressions.

```sh
gregale postgres migration suggest --root apps/orders \
  --base-ref origin/main --head-ref HEAD --file apps/orders/migrations/042.sql --json
```

The preview pins the file, line, and commit pair. The plan adds a nullable
shadow column, updates application writers to maintain both columns,
backfills existing rows in primary-key order, checks parity including
NULLs, switches application reads, and retires the original column after
the rollback window. It includes local SQL for expansion, a repeatable
batch of up to 1,000 rows, and the parity check. Review the application
steps with every writer before using the plan.

Add `--verify --major 16` with the source PostgreSQL major to run the
expansion and backfill on fresh local Docker databases. Expansion runs
both release smoke checks. Backfill measures up to sixteen batches against
the base commit's synthetic workload and budgets, checks parity, and reruns
both smoke checks. For a named policy, all workloads run by default and
`--workload NAME` selects one. The fixture needs at least one non-NULL
source value. Missing observed workload overlap gives an inconclusive
result. Verification covers the expansion and backfill. The plan lists
the application code, switchover, and retirement checks for the rollout.

### Rehearse application writers after backfill

For `migrations/042.sql`, commit `rehearsal/writers/042.json` in the
candidate app directory. Each case uses synthetic rows and includes a name,
one `INSERT` or `UPDATE` on the staged table, and one `SELECT` without a
`WITH` clause that returns a single boolean to check the old read path.
Use deterministic fixture keys so the case can run on its own.

```json
{
  "cases": [
    {
      "name": "clear-quantity",
      "write_sql": "UPDATE orders SET quantity = NULL, quantity_bigint = NULL WHERE id = 1",
      "read_sql": "SELECT quantity IS NULL FROM orders WHERE id = 1"
    }
  ]
}
```

`--verify` runs configured cases once the backfill and both smoke checks
complete on a disposable database. Each case uses the runtime role in a
separate rolled-back transaction. The write must affect at least one row,
the staged columns must still match including NULLs, and the read assertion
must return true. The fixture supports up to eight cases and 16 KiB.
Without a fixture, the report marks writer compatibility `not_configured`.

The `writer_compatibility` report includes the fixture path, per-case
verdicts and reason codes, and `verify_args` pinned to the same base and
candidate commits. Use `--writer-case NAME` to run only that writer case,
or combine it with `--workload NAME` to select the backfill workload as
well. A failed case fails local verification. A case-specific local rerun can
run without a base traffic workload. Each case represents the SQL behavior
you supply.

For a tracked GitHub pull request with managed rehearsal enabled, Gregale
selects the first new migration with a writer fixture in migration order.
It publishes the ordinary smoke and traffic verdict, then queues the staged
writer attempt on a separate disposable database after the first database
is cleaned up. The advisory is tied to the current base and candidate
commits. It includes the writer run ID, case verdicts, and commit-pinned
local rerun arguments in `migration status --pr --json` and MCP. The GitHub
check summary lists the case verdicts. Writer compatibility is advisory by
default.

To require writer compatibility for one staged migration, specify its
repository-relative file and both expected commits.

```sh
gregale postgres migration status --app checkout --pr 42 \
  --base-sha "$BASE_SHA" --head-sha "$HEAD_SHA" \
  --require-writer-pass --writer-migration apps/checkout/migrations/042.sql \
  --wait --timeout 10m --json
```

With `--wait`, the gate keeps polling after the smoke checks pass while the
writer attempt is pending. The gate reports stale commits, a different
migration, missing fixtures, expired evidence, and failed cases separately.
A failed case includes commit-pinned `verify_args` and a POSIX shell command
in the text output. Combine `--require-traffic-pass` and
`--require-writer-pass` to require both results. The GitHub Action accepts
`require-writer-pass` and `writer-migration`; the PR status MCP tool accepts
`require_writer_pass` and `writer_migration`.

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

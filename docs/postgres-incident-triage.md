# Triage a PostgreSQL incident

When an app's database is slow, refusing work or waiting on locks, start with
one report instead of a dozen dashboards. `gregale postgres incident get`
combines the deployments serving the app, provider health, recorded database
wakes, the connection budget and retained PostgreSQL spans for one database,
and suggests a next action. This guide shows how to read that report, sample
live pressure on a running primary, look up the session blocking others and
watch lock waits as they happen. To check credentials, bindings and the
latest release command instead, use
[doctor](postgres.md#diagnose-an-apps-database).

## Read the incident report

```sh
gregale postgres incident get orders --app checkout --since 30m
gregale postgres incident get orders --app checkout --env staging --since 2h --json
```

The report combines serving deployment IDs for the selected scope, cached
provider health, recorded database wakes, the connection budget, and retained
PostgreSQL spans.
It leaves sleeping databases idle. Select a database bound to the app in
that scope. The app and scope can come from the linked checkout. The
lookback defaults to 30 minutes and accepts positive durations up to 30 days.

The span sample covers the whole app. A connection to another database can
contribute to it, and a regression compares the two halves of the effective
sample window. The wake history covers the selected database, can lag, and
lists recorded starts with their timestamps. Each source reports its own
availability and time window. Empty evidence leaves the assessment inconclusive
where it matters. JSON includes stable reason codes, API evidence paths and a
suggested next action. A successful read exits 0 even if the report needs attention.
The `connection_budget` section includes modeled peak demand (reserved
connections for enforced allocations), qualified usable capacity, and the
snapshot expiry. A complete budget includes signed connection headroom.
Zero headroom or a budget overrun suggests reviewing pools and deployment
overlap before adding demand. The snapshot covers the whole database and
represents planning or reservations. Live session occupancy and lock waits
require their own observations. An expired snapshot keeps its timestamps
and removes its numbers from the assessment. See the
[connection budget model](data-api-reference.md#runtime-admission-and-overload).

Agents can use the same report through
[`gregale_get_postgres_incident`](mcp.md#query-postgresql).

Add `--live-pressure` to sample a running native primary during the
incident read.

```sh
gregale postgres incident get orders --app checkout --env production --live-pressure --json
```

`live_pressure` reports the sample time, connections in use against the
primary's ordinary slots, and the selected database's lock waiters,
idle transactions, and oldest idle-in-transaction age. It reports
`observed`, `parked`, or `unavailable`. An observed count of zero means
the source confirmed there were zero at the sample time. The sample
describes current activity and has its own timestamp alongside the
historical spans and modeled connection budget.
The read leaves parked databases asleep and requires account-wide
PostgreSQL read access.

Use `--lock-details` to include live pressure and group the sampled waiters
by blocker, with the blockers affecting the most sampled waiters first.

```sh
gregale postgres incident get orders --app checkout --env production --lock-details --json
```

`live_pressure.lock_details` includes the total and sampled waiter counts,
blocker PIDs and their waiter PIDs, and waiters whose blocker is unknown.
A waiter can appear under several blockers. Prepared transaction waiters
appear in a separate list because PostgreSQL reports a shared placeholder.
The sample sets `truncated` when it covers fewer waiters than the observed
total and `blocker_limit_reached` when any waiter reaches the sample limit
of 20 blocker PIDs. Use `live_pressure.sampled_at` to interpret these
point-in-time relationships.

Each blocker includes a `session` status. An `observed` session includes
the PostgreSQL session state, the age of its open transaction when
available, and whether the blocker was also waiting on a lock. The age
measures time since the transaction started. When session context is
`unavailable`, the report still shows the blocker PID and sampled waiters.
Session context comes from the selected database in the same activity sample.
When available, it includes the client-reported `application_name` and
PostgreSQL's `wait_event_type` and `wait_event`. Use the application name
as a hint when identifying the workload. The CLI also shows the reported
application alongside each root blocker when the sample includes it.

The report traces observed lock chains through blockers that are also
waiting. A root blocker is a session observed at the end of a chain
with no lock wait of its own. Each `root_blockers` entry includes one
example path from waiter to root and the distinct sampled waiters that
reach it directly or indirectly. A waiter can reach several roots.

`unresolved_waiters` records branches that reached a prepared
transaction, a cycle, the blocker list limit, or a point with missing
evidence. A waiter can have both a root and an unresolved branch.
The counts describe the observed sample.

When live pressure observes lock waits, the report includes a
`live_pressure.lock_finding` with code `lock_waits_observed`, the sample
time, and JSON Pointers to the evidence in the report. It becomes the
incident headline ahead of modeled connection pressure or inconclusive
telemetry. Database failures, pending operations, missing serving releases,
and observed app regressions or errors keep priority. The live finding
remains visible alongside those signals.

The finding suggests a read-only follow-up. `collect_lock_details` means
rerunning the incident with `--lock-details`. `inspect_root_blocker` points
to the observed session, which you can look up by PID.
`resample_lock_details` means the
chain evidence is incomplete and a fresh `--lock-details` sample may help
if contention continues.

## Look up a blocker session

```sh
gregale postgres sessions orders --pid 789 --json
```

The targeted read checks the PID directly on the running primary. Pass
`--backend-start TIMESTAMP` with the blocker session's `backend_start`
from the incident when you want to verify that the PID still identifies
the same session. The lookup returns `found`, `gone`, `pid_reused`,
`parked`, or `unavailable`. A matching session includes its state,
transaction age, wait event and reported application when available.
This read requires account-wide PostgreSQL access and leaves parked
databases asleep.

## Watch live lock waits

```sh
gregale postgres incident get orders --app checkout --env production \
  --lock-details --watch --interval 5s --timeout 2m
```

The watch resolves the app binding at startup and polls live diagnostics
for that database. It includes lock details automatically. The interval
defaults to 5 seconds and accepts 1 second to 1 minute. The watch lasts
2 minutes by default and accepts a positive timeout up to 30 minutes.
Use `--since` and `--promotion` with a one-shot incident report.

Add `--json` for one versioned JSON event per line. Each event identifies
the database, app and scope and includes the current `live_pressure`.
The first successful observation emits `snapshot`. Later observations
report `lock_waits_started`, `lock_chain_changed` for changes in counts,
coverage or relationships, and `lock_waits_cleared` after a successful
sample reports zero waiters. Changes in timestamps or transaction ages
alone produce no event.

A missed sample emits `sample_unavailable` with an evidence code.
`sample_recovered` signals fresh evidence when the lock state is the same
as in the last successful sample. Parking emits `database_parked` and
ends the watch with exit code 0. Timeout exits 124 and Ctrl-C exits 130.
The diagnostics read leaves the database's idle deadline untouched.

## Related

- [Managed PostgreSQL](postgres.md)
- [Catch PostgreSQL query regressions around a release](postgres-query-regressions.md) to compare query performance before and after a release
- [Diagnose a PostgreSQL connection with doctor](postgres-doctor.md)
- [Connection pooling with managed PostgreSQL](postgres-connection-pooling.md)
- [Troubleshoot managed PostgreSQL](postgres-troubleshooting.md)

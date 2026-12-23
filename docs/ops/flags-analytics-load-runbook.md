# Flags and analytics: production load run

The load check before feature flags, experiments and product analytics join
beta (ADR-20261210122852, "Checks before the flip"). The journey is
`tests/journeys/flags_load_test.go` (`TestFlagsAnalyticsLoad`). Not published.

**The owner approves the run before it starts.** Each run sends three minutes
of app traffic, 1,200 batches at the ingest limit (up to 120,000 events) and
2,000 above it (mostly refused with 429); the Hobby run also fills that
account's monthly quota.

## Before

- The release under test contains #8679, and the five platform flags are on
  for the accounts below.
- A Scale-plan account for the main run, and a Hobby-plan account for
  `quota_drops` (a Scale account's 5,000,000-event quota is not reached; the
  step skips there).
- Note the number of apid replicas: the ingest limit is per apid process, so
  production accepts up to replicas × 20 batches a second per key.
- Take the first Postgres snapshot (below).

## Run

```sh
DATE=$(date -u +%Y%m%d)
OUT=docs/ops/evidence/$DATE-flags-analytics-prod-load
mkdir -p $OUT

# Scale account: reads, ingest, counts (quota_drops skips).
GREGALE_E2E_FLAGS_LOAD=1 GREGALE_E2E_FLAGS_LOAD_OUT=$OUT/result-scale.json \
  scripts/e2e-journeys.sh --tier full --run '^TestFlagsAnalyticsLoad$' --cli-version <release>

# Hobby account: quota_drops runs.
GREGALE_E2E_TOKEN=<hobby account token> GREGALE_E2E_FLAGS_LOAD=1 GREGALE_E2E_FLAGS_LOAD_OUT=$OUT/result-hobby.json \
  scripts/e2e-journeys.sh --tier full --run '^TestFlagsAnalyticsLoad$' --cli-version <release>
```

Copy each run's journey report next to the JSON as `journey-report-*.md`.

The Hobby run exists for `quota_drops`. Its other checks are informational:
Hobby caps an app at 2 instances and its quota runs out during the ingest
phase, so the reads and counts that the ADR asks for come from the Scale run.

## Postgres snapshots

On the control plane, before, about 90 seconds into the reads, and after each
run, as the schema owner:

```sql
SELECT now(), count(*) FILTER (WHERE state = 'active') AS active,
       count(*) AS connections,
       (SELECT setting::int FROM pg_settings WHERE name = 'max_connections') AS max
  FROM pg_stat_activity;

SELECT xact_commit, xact_rollback, deadlocks, conflicts, temp_bytes
  FROM pg_stat_database WHERE datname = current_database();

SELECT relname, pg_size_pretty(pg_total_relation_size(relid)), n_dead_tup
  FROM pg_stat_user_tables
 WHERE relname IN ('analytics_events', 'analytics_daily', 'flag_event_usage', 'flag_event_names')
 ORDER BY relname;

SELECT calls, round(mean_exec_time::numeric, 2) AS mean_ms,
       round(total_exec_time::numeric) AS total_ms, left(query, 120)
  FROM pg_stat_statements
 WHERE query ILIKE '%analytics_events%' OR query ILIKE '%flag_event%'
 ORDER BY total_exec_time DESC LIMIT 10;
```

Healthy means: connections stay well under `max_connections`, no new
deadlocks, no rollback spike, and the statements above keep their mean time
within a few times their before value. Save the output as `postgres.md`.

## Evidence README

`$OUT/README.md` records, with the numbers from the JSON files:

| ADR check | Where it shows |
|---|---|
| Runtime reads from many instances, no 5xx, SDKs fresh | `runtime_reads`: `status`, `instances_seen`, `slowest_instance_to_new_version`, `instances_stale_after_bound` = 0 |
| Ingest and `track()` at the limit, no 5xx | `ingest_at_limit.status`, `runtime_reads.tracked` |
| 429 with `Retry-After` above the limit | `ingest_above_limit`: `status[429]` equal to `429_with_retry_after` and to `429_ingest_limit` (the key's own limit, not the per-IP auth-failure limiter), no `401` |
| Over-quota events dropped, counted, not stored | `quota` (Hobby run): `events_dropped_for_quota` = 100, `dropped_events_exported` = 0 |
| Not billed | No billing or meter code reads flag events (`pkg/billing`, `pkg/meter`); events have no usage line |
| Series and export match what was sent | `counts`: accepted, series and export equal per event |
| Postgres healthy | `postgres.md` |

Also record the release, the apid replica count, the client machine, and
anything that failed with its cause, as the realtime beta evidence does
(`20261123-realtime-core-beta-load`).

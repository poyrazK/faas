# ADR-20261130160000: Data API scheduled jobs

- Status: Accepted
- Date: 2026-11-30
- Related: ADR-20261022121642 amendment 1 (drain schedule crons),
  ADR-045 (alert rules, cron failure source), ADR-749 (notification
  channels), ADR-20261129150000 (MCP data tools subject)

## Context

Data API owners need periodic database work: delete expired sessions,
roll up yesterday's orders, expire trials. Today that takes a separate app
with a cron and a database client, or an external scheduler with a server
key. The Data API already wakes on a platform cron for its drain schedule.

## Decision

Owner decisions (2026-11-30, all recommended):

1. **Jobs call RPCs only.** A job calls one function the API exposes, with
   fixed JSON arguments. The SQL lives in migrations, reviewed and typed; the
   platform stores no SQL.
2. **Jobs run as a cron identity under RLS, never the owner.** The runtime
   runs all SQL as its binding login role and RLS tells callers apart by
   JWT claims, so a job's request carries `gregale_access: "cron"` and
   `gregale_cron_job: "<job>"`, and `sub` only when the job names a subject
   (`--as USER`). Policies written for users see no `sub` and match nothing;
   tables a job works on get a policy on `gregale_access = 'cron'`. The
   function is an ordinary API RPC (`@gregale:rpc`); the API never exposes
   `SECURITY DEFINER` functions. There is no separate PostgreSQL role: the runtime
   cannot switch to roles other than its binding login (owner role claims
   are refused by design), and the job reaches only what its function does.
3. **Platform app crons schedule jobs.** Each job is one cron on the Data
   API app with path `/__gregale/jobs/<job>?call=<schema.function>[&as=<subject>]`.
   Jobs count toward the plan's cron limits (Free has none), get the cron
   run history, run-now, retries, missed-run handling and alert rules
   that already exist.
4. **First batch:** run history (`data-api cron runs`), run now
   (`data-api cron run`), failure alerts (`--alert CHANNEL`), and a journey.

Details:

- **Definitions are owner config, not the path.** Each job is the sealed
  app secret `DATA_API_JOB_<NAME>` holding
  `{"function":"api.cleanup","args":{...},"subject":"..."}`. Only the
  platform's cron dispatch carries `x-faas-cron: true` (the public boundary
  strips inbound `x-faas-*`), but the runtime still takes the function,
  arguments and subject from its own config: a forged header could at most
  run a defined job early. The cron path's `call` and `as` mirror the
  definition so `cron list` can show it without reading sealed secrets;
  the runtime answers 409 `data_api_job_mismatch` when they differ.
- Job names: `[a-z][a-z0-9_]{0,31}` (`DataAPIJobNameMaxLen`); arguments are
  a JSON object of at most 4 KiB (`DataAPIJobArgsMaxBytes`).
- **Runtime route.** `POST /__gregale/jobs/<job>` with `x-faas-cron: true`
  waits for an engine slot like a request, signs the cron claims and calls
  `POST /rpc/<function>` on PostgREST with the arguments. The function must
  be one the API exposes. It answers 200 with
  `{version, job, function, duration_ms, result}` (an array result is
  summarized as `{"rows": N}`; other results are cut to 1 KiB), 404
  `data_api_job_unknown`, 409 `data_api_job_mismatch`, 503 when busy, or
  500 `data_api_job_failed` with PostgREST's code and message. Every run
  logs one `data_api_job` line. Job requests are not Data API usage, like
  the drain; the cron invocation is metered as any cron.
- A job runs within the Data API's request deadline (15 s): long work is
  batched and runs more often. `skip_if_running` is on. (Amended
  2026-12-06: the cron sets no timeout of its own; apid accepts
  `timeout_seconds` only on command crons, and the 30 s value refused
  every `cron add` on prod.)
- **Failure alerts** are alert rules on the Data API app:
  `failed_invocations`, `failure_source: cron`, the job's `cron_id`,
  `gte --alert-after N` (default 1) over 24 h, delivered to the named
  notification channels. `cron remove` deletes the job's rule.
- **CLI.** `gregale data-api cron add NAME JOB --call SCHEMA.FUNCTION
  --schedule CRON [--args JSON] [--as SUBJECT] [--timezone TZ]
  [--alert CHANNEL] [--alert-after N]` stores the definition, restarts the
  API (as `configure` does) and creates or updates the cron; `cron list`,
  `cron run NAME JOB` (fires now and waits for the outcome), `cron runs
  NAME JOB`, `cron remove NAME JOB`.

## Consequences

- No apid, schedd or schema change; the runtime gains one route.
- A changed job definition needs a restart of the Data API (done by the
  CLI, or on the next wake when parked).
- Jobs need a runtime from this release; on an older runtime runs fail
  with 404 and the CLI hint says to run `gregale data-api deploy`.

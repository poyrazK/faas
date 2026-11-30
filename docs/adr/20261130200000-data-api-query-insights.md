# ADR-20261130200000: Data API query insights

- Status: Accepted
- Date: 2026-11-30
- Related: ADR-20261129150000 (MCP data tools: apid holds the server key),
  ADR-20261130180000 (row history), the query-shape request logs behind
  `data-api diagnostics`

## Context

"Why is my API slow?" ends in a missing index nearly every time. The runtime
can already log each request's redacted query shape (`DATA_API_QUERY_SHAPES`),
and `data-api diagnostics --sort p95` ranks shapes by gateway latency, but the
shapes are off by default, nothing says which shape costs the most database
time, and nothing turns a slow shape into the index that fixes it. Owners
read `EXPLAIN` output by hand or ask an agent to guess from the schema.

## Decision

Owner decisions (2026-11-30, all recommended):

1. **Query shapes on for new Data APIs.** `data-api create` stores
   `DATA_API_QUERY_SHAPES=1`. A shape names columns and operators, never
   values, so it adds no customer data to logs. Existing APIs keep their
   setting; `configure --query-shapes on|off` changes it, and `insights`
   suggests it when it sees unshaped requests.
2. **Rank by database time.** `data-api insights NAME` reads the retained
   request log and groups shaped requests by shape id. Each shape carries
   the database transaction's p50/p95/p99 (from `database_timings`, which
   covers pool wait and SQL) beside the gateway latency, and its total
   database time in the window, the default order: frequent cheap queries
   can cost more than rare slow ones. Records whose shape does not hash to
   its id are dropped so a forged log line cannot put names into advice.
3. **Index advice from the live indexes, through the runtime.** The runtime
   answers `GET /__gregale/indexes` (server key without permissions and
   without an Origin only) with each exposed table's planner row estimate,
   size and valid indexes, read in a READ ONLY transaction from the catalog.
   The CLI and the MCP tool reach it through apid's MCP data read route
   (operation `indexes`), since apid holds the server key; no other
   component learns a database credential. Advice: B-tree on the equality
   columns, then one range column, else up to two ORDER BY columns;
   containment filters get GIN; a non-partial index of that method leading
   with one of those columns serves the shape; tables under 1,000 estimated
   rows get a note instead; text filters point to search.
4. **`--write-migration` writes `CREATE INDEX IF NOT EXISTS`**, with the
   usual `SET LOCAL lock_timeout`, as the next numbered file in
   `migrations/sql`. Not `CONCURRENTLY`: Data API migrations run in one
   transaction, which `CONCURRENTLY` cannot. The build blocks writes (not
   reads) to the table; tables of 1 GiB or more get a warning in the
   output and the file.
5. **Extras.** `--compare-deploy` reads the live and the previous non-failed
   deployment's logs and shows each shape's p95 change. A slow-query alert:
   `--alert-over DURATION` stores `DATA_API_SLOW_QUERY_MS` (10 ms to 60 s),
   so the runtime logs a `data_api_slow_query` line for each request whose
   transaction takes at least that long, and replaces the app's one
   `log_search_matches` rule `data-api-slow-queries` (log query
   `q=data_api_slow_query`) delivering to notification channels.
   `gregale_get_data_insights` (toolset diagnose, `data:read`) gives agents
   the same report; a journey covers the CLI.

The ranking, comparison and advice live in `pkg/dataapiinsights`, shared by
the CLI and the MCP bridge.

## Consequences

- The alert counts slow requests in a window; it is not a p95 alert. A true
  latency-percentile alert needs a metric the platform does not keep per
  Data API shape.
- Reports are bounded samples of retained logs (the diagnostics record and
  byte bounds), not complete traffic counts.
- Index advice needs the MCP data tools on (read-only is enough). Without
  them the report still ranks shapes and says how to turn advice on.
- The runtime digest changes (new module, routes and setting), so existing
  APIs pick up `indexes` and slow-query logging on their next
  `data-api deploy`; an older runtime answers 404 and the report says so.

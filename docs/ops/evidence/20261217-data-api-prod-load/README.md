# Data API production load run (2026-12-17)

The production load run that gates the Data API beta (ADR-20261209125254),
approved by the owner before it started. `TestDataAPILoad` (branch
`test/data-api-prod-load`, 51186ab35d), driven by the released
v0.1.18-rc.408 CLI against `https://api.gregale.dev` on the owner's Scale
account, 2026-12-17 12:51–13:30 UTC: a disposable us-east-1 database and a
512 MB Data API, rate limit 10/s burst 20, engine pool 4.
`measurements.json` is the journey's own record.

**Correction, 2026-12-20.** `measurements.json` says `"pool": 2` and this
page said the same. The journey wrote that number without reading it from
the API. The run set no pool, and a 512 MB API defaults to an engine pool of
4 (ADR-20261021180534 amendment 1). The pool step agrees: 88 three-second
calls served in 68 s is about four at a time. The journey now records the
pool that `data-api health` reports. The file is left as the run wrote it.

| Check (ADR) | Result |
|---|---|
| Sustained anonymous and signed-in reads and writes at the rate limit, no 5xx | 4,800 requests in 2 min (4 users × 8/s + anonymous 8/s): 3,840 × 200, 960 × 201, 0 × 5xx; p50 252 ms, p95 330 ms. 960 writes accepted, 960 stored |
| Above the limit: 429 with `Retry-After`, nothing admitted past it | 900 requests at 30/s for 30 s: 319 × 200 (bound 330 = burst + rate × t), 581 × 429 `data_api_rate_limited`, all with `Retry-After` |
| Engine pool saturated: 503 with `Retry-After` after admission waits, then recovery | 24 concurrent callers of a 3 s function for 60 s: 88 × 200, 128 × 503 `data_api_overloaded`, all with `Retry-After`; serving again 1.8 s after the pressure stopped |
| Bulk import of at least 1,000,000 rows that completes and verifies | `data-api import`: 1,000,000 rows in 128 s; count and checksum `1000000:499500000` match |
| Usage reported matches the requests sent | Exact for user (4,248), anonymous (960), server (5) and error (128) requests. Rejected: 582 reported against 581 the client saw (see below) |
| Control plane and database node healthy throughout | `data-api health` healthy before and after; no 5xx other than the expected 503s |

**The one rejected request.** Every request the journey sends goes through
its tally, and the import uses the migration tunnel, not the API. The extra
count is most likely a `GET` the Go HTTP client retried by itself after a
reused connection dropped during the 30/s burst: the server refused both
attempts and the client saw one. The journey's step fails on any difference,
so the run is recorded as 13 of 14 steps passing.

**Earlier attempts the same day.** The first run stopped at the pool step:
every call to the 3 s function got 404 because the journey's release never
granted it to the API's login role (fixed in 51186ab35d). Two earlier tries
never sent traffic (database creation refused: stale usage from a stuck clone
reservation, fixed in #8924; then the account's database limit).

Cleanup: the journey deleted its app, Data API and database; no `e2ej-`
resources remained.

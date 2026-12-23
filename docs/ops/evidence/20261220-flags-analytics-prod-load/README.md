# Flags, experiments and product analytics: load run against production (2026-12-20)

Evidence for the load check of
[ADR-20261210122852](../../../adr/20261210122852-flags-experiments-analytics-beta.md),
run as [the runbook](../../flags-analytics-load-runbook.md) describes.
Production `https://api.gregale.dev` on release `v0.1.18-rc.415` (apid
`9f8ec90abc`, which includes #8894 and #8908), one apid replica, one client
machine (a macOS laptop on a home connection). Journey:
`tests/journeys/flags_load_test.go` (`TestFlagsAnalyticsLoad`) from branch
`fix/flags-load-journey-key` (#9056), run with the rc.415 CLI:

```sh
GREGALE_E2E_FLAGS_LOAD=1 GREGALE_E2E_FLAGS_LOAD_OUT=result-scale.json \
  go test ./tests/journeys -run '^TestFlagsAnalyticsLoad$'   # owner Scale account
GREGALE_E2E_TOKEN=<Hobby fixture token> GREGALE_E2E_FLAGS_LOAD=1 GREGALE_E2E_FLAGS_LOAD_OUT=result-hobby.json \
  go test ./tests/journeys -run '^TestFlagsAnalyticsLoad$'   # Hobby journey fixture
```

## Result

| Check | Result | Source |
|---|---|---|
| Runtime reads from many instances, no 5xx, SDKs fresh | Scale: 40,083 `/checkout` requests, all 200, from 4 instances; p50 223 ms, p95 279 ms, p99 2,288 ms; every instance served the rollout change (config version 2 → 3) within 1 s, 0 stale | `result-scale.json` `runtime_reads` |
| Ingest and `track()` at the limit, no 5xx | Scale: 1,200 batches at 20/s, all 200, 120,000 events accepted; 40,083 `track()` calls queued | `ingest_at_limit`, `runtime_reads.tracked` |
| 429 with `Retry-After` above the limit | Scale: 1,932 batches at 152/s; 288 accepted (the key's 20/s), 1,644 answered 429, all with `Retry-After` and all `api_rate_limited` (the key's own limit); no 401 | `ingest_above_limit` |
| Over-quota events dropped, counted, not stored | Hobby (100,000 events a month): the at-limit step reached the quota (85,988 accepted, 34,012 dropped); one more batch of a new event: 100 of 100 dropped for the quota, 0 exported; month total 64,812 dropped | `result-hobby.json` `quota` |
| Not billed | No billing or meter code reads flag events (`grep` of `pkg/billing`, `pkg/meter` finds no flag or analytics event reads) | code |
| Series and export match what was sent | Scale `load_ingest`: 148,800 accepted = series = export. Hobby: `load_ingest` 85,988 and `checkout_viewed` 14,012, accepted = series = export | `counts` |
| Postgres healthy | 142–149 of 190 connections throughout, 1–2 active, deadlocks constant at 23, no conflicts | `postgres.md` |

### SDK delivery

The SDKs queued 40,083 `checkout_viewed` events on Scale and reported 337 of
them (0.84%) as dropped (`droppedEvents()`, `result-scale.json`
`runtime_reads.sdk_dropped`); the series holds exactly the other 39,746. A
dropped batch is a failed delivery the SDK does not retry, by design, and it
is counted. The journey fails above 1%. Hobby dropped none of 14,012.

## What failed, and why

- **Scale `counts_match`** in the passing run: the `checkout_viewed` export
  failed on the client machine (`no space left on device` writing the
  download), after its series matched. The Hobby run exported
  `checkout_viewed` with matching counts.
- **Hobby `runtime_reads`**: Hobby caps an app at 2 instances; the run asked
  for 4 warm ones, was refused, and its reads reached 1 instance (and 1,623
  answered 429 at the gateway's plan limit). The many-instance check is the
  Scale run's; `scale_out` now warms as many as the plan allows.
- **Earlier runs** (`result-scale-20261216.json`, `result-scale-keybug.json`,
  `journey-report-scale-keybug.md`): above the limit, 10 batches answered 401
  and every later one `auth_rate_limited`. The journey had revoked its own
  ingest key: `ingestKey` deleted it in the `ingest_at_limit` subtest's
  cleanup, so later steps sent a revoked key, and 10 401s trip the per-IP
  auth-failure limiter on `/v1/events`. The same runs counted 1 instance
  because the test app made its instance ID before the snapshot, so every
  restored instance reported the same one. Both are fixed in #9056. #8894
  (a failed key lookup answers 503, not 401) was made for the first
  diagnosis; it is still correct, but it was not the cause.

## Files

- `result-scale.json`, `result-hobby.json`: the passing runs' measurements.
- `journey-report-*.md`: each run's `go test -v` output (owner email
  redacted).
- `postgres.md` and `pg/`: Postgres snapshots before, during and after.
- `result-scale-20261216.json`, `result-scale-keybug.json`: the earlier runs.

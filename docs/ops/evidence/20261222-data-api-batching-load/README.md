# Data API production load run with engine batching (2026-12-22)

`TestDataAPILoad`, approved by the owner before it started, driven by the
released v0.1.18-rc.417 CLI from a Mac against `https://api.gregale.dev`,
17:38 to 18:12 UTC: a disposable us-east-1 database and one 512 MB Data API
instance, engine pool 4, rate limit 10/s burst 20, engine batching on
(ADR-20261220183129). `measurements.json` is the journey's own record.

## What one instance serves

New in this run: closed-loop readers for 10 s a step, on the same API with
batching on and then off. Every answer was 200.

| Callers | On: served/s | On: p50 / p95 | Off: served/s | Off: p50 / p95 |
|---|---|---|---|---|
| 4 | 20.6 | 172 / 231 ms | 17.8 | 217 / 226 ms |
| 8 | 44.9 | 171 / 189 ms | 35.4 | 219 / 236 ms |
| 16 | 83.5 | 174 / 321 ms | 54.0 | 284 / 386 ms |
| 32 | 145.6 | 193 / 322 ms | 54.9 | 674 / 797 ms |

Without batching the instance is full at about 55 a second. With it, 32
callers did not fill it: p50 rose only from 172 to 193 ms, so 146 a second is
a floor, not the maximum. About 150 ms of each time is the path from the Mac.

## The beta checks, against 2026-12-17

| Check | 2026-12-22 | 2026-12-17 |
|---|---|---|
| 4,800 mixed requests in 2 min | no failures, 960 of 960 writes stored; p50 190 ms, p95 295 ms | no failures, 960 of 960; p50 252 ms, p95 330 ms |
| One user at 30/s for 30 s | 319 served (bound 330), 581 × 429 with `Retry-After` | 319, 581 |
| 24 callers of a 3 s function | 88 served, 103 × 503 with `Retry-After`; serving again after 0.2 s | 88, 128; 1.8 s |
| 1,000,000-row import | 150 s, count and sum match | 128 s, match |
| Usage matches requests | **failed:** 583 rejected reported, 581 sent | 582 against 581 |

## The failed check

At each cold boot guest-init asks the app for `GET /openapi.json` on loopback
without a credential. The runtime answered 401 and counted it as the
customer's rejected request. That matches the two extra here, and probably
the one on 2026-12-17, which that page put down to a client retry. The change
that adds this page stops counting the probe. Caps and served-request counts
were never affected. The same probe was logged as a failed sign-in, which
`data-api health` counts; that stops too.

`measurements.json` has no `usage_reported`, because the journey kept the
report only when it matched. The last report in the run's log was user 4,248,
anonymous 961, server 5, rejected 583, error 103. The journey now records it.

## Measured by hand the same day

On another disposable API on rc.417 (us-east-1, deleted), not part of
`measurements.json`:

- **Transaction time:** 40 sequential reads each with batching on and off.
  Database transaction p50, from the runtime's request log, was 16.9 ms on
  and 63.8 ms off; request p50 from the Mac was 170 ms and 221 ms.
- **Snapshot restore:** the API idled until it parked, then served a request,
  twice. Each first request answered 200 (2.5 s and 2.6 s) and `data-api
  health` was healthy with batching on: 9, then 15 transactions batched, 0
  read commits refused by the database.

Cleanup: the journey deleted its app, Data API and database.

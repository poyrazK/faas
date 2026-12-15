# Gregale Issues — Part B re-run on rc.400, 2026-12-08

Owner-approved run on prod (release v0.1.18-rc.400, which carries #8532 and
#8553): 50 req/s for 10 min. It repeats Part B of
[the 12-07 run](../20261207-issues-prod-load/README.md) to check the
release's HTTP grouping (ADR-20261207120000, `http-status-v1`), one of the
checks before the beta flip (ADR-20261207194149).

## Setup

- Throwaway Node app `issload-1208` (512 MB) on the owner account (Scale
  plan), the same `server.js` as on 12-07: `/fail500/*` returns 500,
  `/fail502/*` returns 502. Made public for the run, then deleted and purged.
  No live instances remained afterwards.
- One k6 client (`partB.js`): `GET /fail500/orders`, `/fail500/users`,
  `/fail502/payments` and `/fail502/search` at random, 50 req/s for 10 min
  (12:29:41–12:39:42 UTC).
- Prod control plane (bhs-1) sampled read-only every 30 s (`samples.log`).
- One smoke probe each to `/fail500/x` and `/fail502/y` before the run.

## Result

| | Result |
|---|---|
| Requests | 30,001 (49.99/s) |
| 500 / 502 / other | 15,120 / 14,881 / 0 |
| Latency (edge, client-side) | p50 159 ms · p95 168 ms · p99 614 ms · max 1.04 s |
| Issues | **2** |
| HTTP 500 Internal Server Error from the app | 15,121 events: orders 7,581 · users 7,539 · smoke 1 |
| HTTP 502 Bad Gateway from the app (a service it calls failed) | 14,882 events: search 7,454 · payments 7,427 · smoke 1 |

- **Grouping:** one issue per status and class, as #8553 intends. On rc.398
  the same load made one issue per route (four, plus the smoke probes). The
  502 is the `upstream_5xx` class and its title says the app's dependency
  failed, not the platform.
- **Counts:** event counts equal the requests exactly (15,120 + 1 and
  14,881 + 1). The gateway recorder stored 3,304 representative rows and
  folded repeats into the counts.
- **Routes:** each issue's detail lists its routes with per-route counts that
  add up to the issue's total. Gateway HTTP routes carry the method
  (`GET /fail500/orders`). The CLI before rc.400 does not print `routes`
  (it has no such field); the rc.400 CLI does.

## Control plane during the run

25 samples. apid stayed `active`, RSS 245–262 MB, at most 3 active Postgres
connections (138–145 total).

Load average was 10.7–12.1, but it was already 11.4 when the run started
(12:29:39) and did not move with it. The baseline on 12-07 was 0.5–0.7. The
load came from an orphaned CI `go test` under `faas-build-runner.service`
(the self-hosted Actions runner on bhs-1), parent PID 1, running since 08:51
UTC with two `compile` processes at ~3 GB RSS each, and bhs-1 swapping
(si ~2.8 GB/s, iowait 44–49%). Issues ingest and the API kept up regardless;
the p99 of 614 ms (193 ms on 12-07) is the likeliest sign of it.

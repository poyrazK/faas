# Gregale Issues — prod load run, 2026-12-07

Owner-approved run on prod (release v0.1.18-rc.398), part of the Issues
preview → beta path (`docs/issues.md`). Baseline before #8532 and #8553 ship.

## Setup

- Throwaway Node app `issload-1207` (512 MB) on the owner account (Scale plan),
  running on one compute node (bhs-2). Paths `/fail500/*` return 500 and
  `/fail502/*` return 502. Made public for the run, then deleted and purged.
  No live instances remained afterwards.
- Load from one k6 client (`partA.js`, `partB.js`). Prod control plane (bhs-1)
  sampled read-only every 30 s (`samples.log`): load average, apid state and
  RSS, Postgres active/total connections, apid issue metrics.

## Part A — SDK exception ingest (15:50:54–16:02:56 UTC)

`POST /v1/apps/issload-1207/issue-events` with an ingest token: 10 events/s for
10 min, then 30 events/s for 2 min. Five exception types, unique event and
request IDs.

| | Result |
|---|---|
| Sent | 9,600 |
| Accepted (202) | 9,600 |
| 429 | 0 |
| Other errors | 0 |
| Latency | p50 172 ms · p95 208 ms · p99 269 ms · max 8.43 s |
| Stored (`issue_events`, distinct event_id) | 9,601 (9,600 + 1 probe) |
| Issue event counts | 1,916 + 1,949 + 1,911 + 1,926 + 1,898 = 9,600 |

No accepted event was lost. Each exception type grouped into exactly one issue.

The 429 path was **not exercised**: the account is on Scale, whose ingest cap
(40 events/s) is above the approved 30/s burst. The approved plan assumed Pro's
600/min (10/s) cap. Checking over-cap behaviour needs a Pro/Hobby account or a
higher burst.

The 8.43 s max is a single outlier (p99 269 ms). No 5xx or timeout went with it.

## Part B — app-returned 500/502 (16:03:05–16:13:07 UTC)

`GET https://issload-1207.gregale.app/fail50x/<route>` at 50 req/s for 10 min
(four routes, two per status).

| | Result |
|---|---|
| Requests | 30,000 (49.99/s) |
| 500 / 502 / other | 14,971 / 15,029 / 0 |
| Latency (edge, client-side) | p50 158 ms · p95 164 ms · p99 193 ms · max 707 ms |
| apid `app_errors_recorded_total` | 3,272 rows, 3,266 dedupe merges |
| Stored HTTP issue events | 1,632 (500) + 1,629 (502) |
| Issue event counts | 7,446 + 7,637 + 7,583 + 7,334 = 30,000 |

Event counts match the requests exactly. The gateway recorder stores
representative rows and folds repeats into the counts.

**Grouping on rc.398:** one issue per route — four issues, plus two more from
the bare `/fail500` and `/fail502` smoke probes. 502s are titled "HTTP 502 Bad
Gateway on GET …", which reads as a platform fault. #8553 (merged, unreleased)
changes this to one issue per status + error class (500, and `upstream_5xx` for
app-returned 502/503/504), with the routes listed inside. Re-run Part B after
release to confirm 2 issues.

## Control plane during the run

41 samples. Peak load average 2.33 (baseline 0.5–0.7). apid RSS 235–242 MB.
At most 4 active Postgres connections (138–139 total). apid never left
`active`. No incident.

## Part C — over the ingest cap (19:28:58–19:31:59 UTC)

Separately approved by the owner: a second throwaway app, `issload429-1207`
(Scale, cap 2,400 events/min). `POST /issue-events` at 60 events/s for 3 min
(`part429.js`), 1.5× the cap.

| | Result |
|---|---|
| Sent | 10,800 (59.95/s) |
| Accepted (202) | 7,200 = 2,400 × 3 minutes |
| 429 | 3,600, all with `Retry-After: 60` and `application/problem+json` |
| 5xx / other | 0 / 0 |
| Latency | p50 167 ms · p95 218 ms · p99 347 ms · max 774 ms |
| Stored (`issue_events`, distinct event_id) | 7,200 |
| Issue event counts | 2,386 + 2,487 + 2,327 = 7,200 |

The cap is exact per app-minute. Requests over it are refused, never accepted
and then dropped. Every accepted event is stored and counted. The 429 body is
the documented problem shape:

```json
{"type":"about:blank","title":"Issue limit exceeded","status":429,
 "code":"issue_rate_limited","detail":"issue reporting limit reached",
 "limit":2400,"observed":2401,"docs_url":"https://gregale.dev/docs/issues#limits"}
```

Control plane (`samples429.log`, 6 samples): peak load 0.74, apid RSS ≤ 286 MB,
≤ 2 active Postgres connections, apid always `active`. The app was deleted and
purged, with no live instances left.

## Follow-ups

1. After #8532 and #8553 release: re-run Part B and check for two issues
   (`HTTP 500 … from the app`, `HTTP 502 … from the app (a service it calls
   failed)`) and the route list.
2. ~~Test the over-cap 429 path~~ — done, Part C.

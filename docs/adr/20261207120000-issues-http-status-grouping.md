# ADR-20261207120000 · HTTP issues group by status and class; app exceptions claim their requests

- **Status:** accepted.
- **Date:** 2026-12-07
- **Amends:** ADR-380 (Gregale Issues) grouping of gateway-observed HTTP 5xx occurrences.
- **Findings:** Issues prod hunt r118, r119, r124 (2026-12-05).

## Context

The gateway records every 5xx the app answered as an HTTP occurrence whose
fingerprint is its route template, status and error class. On production:

1. **r118.** One failing handler opened one issue per method and path:
   `GET`, `POST` and `HEAD /status` were three issues, and one broken backend
   behind a frontend opened four (`/`, `/index.html`, `/api`, `/health`).
2. **r119.** Every app-answered 5xx was the class `unhandled`, so a 502 from
   the app's own proxy (a dependency down) read like a crash in its code, and
   the same failure the app's SDK had reported as an exception also opened a
   causeless `HTTP 500` issue.
3. **r124.** Production keeps the request-ID journal on the gateways
   (`local_request_id_journal`), but issue detail only read the control-plane
   journal, so request-ID-only exceptions never linked to the request debugger.

## Decision

1. **Grouping version 4, `http-status-v1`.** apid records gateway HTTP 5xx
   occurrences with this strategy: one group per app, status and error class,
   across routes and methods. The gateway's per-route fingerprint is no longer
   used for issues (it still keys `app_errors`). Issue detail lists the
   window's busiest routes (`routes`, at most `api.IssueRoutesMax` = 20); split
   rules on `route` separate a route that fails differently. Reporters may
   select the strategy only for `source_kind` `http` with a 5xx status.
   Existing version-1 HTTP issues keep their identity; new occurrences open
   version-4 issues once, which is the one-time cost of the change.
2. **`upstream_5xx`.** A 502, 503 or 504 the app answered gets the existing
   `upstream_5xx` class (`api.IssueUpstreamErrorClass`) and its own issue,
   titled as a failure of a service the app calls. A 5xx the app never began
   to answer stays `wake_failed` and opens no issue.
3. **Exceptions claim their requests.** A gateway HTTP record whose request ID
   matches an event the app itself reported (any non-`http` source) joins that
   issue and is not stored or counted again (outcome `attached_exception`).
   Because the SDKs send at once and the gateway batches for up to five
   seconds, apid holds each record until ten seconds after its request
   (`httpIssueExceptionGrace`; at most 4,096 held, 256 per app; past the bound
   it records at once). HTTP issue recording was already a best-effort,
   in-memory path; the hold does not change that. A report arriving later
   leaves both issues.
4. **Request links through the gateways.** Issue detail (API and dashboard)
   resolves up to three unlinked occurrences with a request ID per page
   through the request debugger's resolution, which asks the gateways'
   node-local journals. A link is kept only when the request ran on the
   occurrence's deployment and, when the occurrence has a trace ID, on that
   trace.

## Consequences

- Fewer, larger HTTP issues; the route breakdown replaces per-route issues.
  Alerts keyed on new issues fire once per app and status class after deploy.
- Distinct bugs on different routes with the same status share an issue until
  a split rule separates them.
- Not done here: flagging an `upstream_5xx` issue when the upstream is another
  Gregale app that had a platform fault at that moment, and the ingest-time
  request/trace consistency check against node-local journals.

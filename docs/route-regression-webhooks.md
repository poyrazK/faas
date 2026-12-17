# Route regression webhooks

App webhooks can notify your systems when Gregale's route regression detector
finds that a route has regressed or later recovered. A route regresses on
latency (its p95 rose), on errors (it returns HTTP 5xx materially more often
than on the previous deployment), or on both. Subscribe to either event
or both:

```sh
gregale webhook create --app checkout-api \
  --target-url https://ops.example.com/gregale/regressions \
  --secret "$WEBHOOK_SECRET" \
  --event debug.regression.detected \
  --event debug.regression.resolved
```

`debug.regression.detected` is enqueued when an observation first becomes
active, including when a previously resolved regression is detected again.
`debug.regression.resolved` is enqueued when the observation is resolved by
the detector or from the debugger lifecycle controls. Routine detector refreshes
do not generate more deliveries. Each transition and its webhook rows commit
atomically; the existing app-webhook dispatcher signs, retries, and exposes
dead deliveries for replay.

The event payload is metadata-only:

```json
{
  "app_id": "...",
  "deployment_id": "...",
  "route": "POST /checkout",
  "kind": "latency",
  "p95_ms": 183,
  "p95_base_ms": 41,
  "affected_count": 823,
  "regression_factor": 4.46,
  "error_rate_pct": 0.2,
  "error_rate_base_pct": 0.1,
  "error_count": 2,
  "first_detected_at": "2026-09-27T10:41:13Z",
  "last_detected_at": "2026-09-27T10:46:13Z",
  "state": "active",
  "transition_id": "2026-09-27T10:41:13Z",
  "resolved_at": null,
  "suspected_dependency": {
    "type": "app_dependency",
    "kind": "postgresql",
    "name": "SELECT orders",
    "p95_base_ms": 82,
    "p95_ms": 191,
    "regression_factor": 2.33
  }
}
```

`kind` is `latency`, `errors` or `latency_and_errors`:

- `latency`: the route's p95 is at least 1.2x the previous deployment's, across
  at least 100 slower requests.
- `errors`: the share of HTTP 5xx responses rose by at least 5 percentage
  points and at least doubled, with at least 10 failed requests and at least
  50 requests on each deployment. `error_rate_pct` and `error_rate_base_pct`
  are the share after and before the deployment; `error_count` and
  `affected_count` are the failed requests, and `regression_factor` is 1.00
  unless the p95 also rose.

Each deployment and route has one observation. When a latency regression later
starts failing too, the observation reopens as a new incident: it becomes
`active` again even if you had acknowledged or dismissed it, gets a new
`transition_id`, and sends another `debug.regression.detected` with `kind`
`latency_and_errors`. Payloads sent before error-rate detection have no
`kind`; they are latency regressions.

`suspected_dependency` names the database, cache, HTTP, RPC or messaging
dependency most likely behind the regression on that route. It is present when
the app's spans reach the debugger (for example with
[request tracing](tracing.md)) and a dependency crossed the regression
thresholds; otherwise it is `null`. The name is a bounded identity such as
`SELECT orders` or an HTTP host, never a query value, key, URL path or
credential.

`reason` says why the dependency was named:

- `latency`: its p95 regressed most between the previous and the regressed
  deployment. This is preferred, because the route regression itself is a
  latency signal.
- `failures`: this dependency started failing more often. An `errors`
  regression looks for a failing dependency first; a `latency` regression only
  falls back to one when none of its dependencies slowed down. The suspect then also carries `baseline_error_rate_pct`,
  `error_rate_pct` and, when the spans report one, `error_type`:

```json
"suspected_dependency": {
  "type": "app_dependency",
  "kind": "http",
  "name": "api.stripe.com",
  "p95_base_ms": 40,
  "p95_ms": 41,
  "regression_factor": 1.03,
  "reason": "failures",
  "baseline_error_rate_pct": 0,
  "error_rate_pct": 12.5,
  "error_type": "503"
}
```

Suspects recorded before failure attribution have no `reason`; they are
latency suspects.

The detector does not include request bodies, user identifiers, IP addresses,
or trace/span contents in these webhook payloads. Delivery is at least once;
verify the signature and deduplicate using the delivery ID in the signed
envelope/headers. `transition_id` identifies one route/deployment lifecycle
transition in the event data.

For a 5xx regression detected between production releases, the event includes
`incident_id` with the prefix `regression-`. A matching resolution and retries
of the original delivery carry the same ID. Use
`gregale alert incident get <incident-id>` to read the route, affected release,
baseline release, and recorded error rates. The debugger keeps the exact
failed request behind the app's diagnostic access checks. Agents can pass the
ID to [`gregale_get_incident_bundle`](mcp.md#incident-evidence-bundles).
